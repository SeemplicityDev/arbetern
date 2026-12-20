package datadog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/justmike1/arbetern/internal/text"
)

const (
	maxOnCallPeople = 10
	maxOnCallName   = 100
	maxOnCallEmail  = 200
	maxEscalation   = 10
	teamsPageSize   = 100
)

var (
	uuidRe       = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	teamHandleRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)
)

// OnCallPerson is one person a Datadog On-Call schedule or team has on call.
type OnCallPerson struct {
	Name  string
	Email string
}

type jsonAPIRef struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type jsonAPIRelationship struct {
	Data json.RawMessage `json:"data"`
}

// ids are the ids of the relationship's data, one object or a list, that are of type kind.
func (r jsonAPIRelationship) ids(kind string) []string {
	data := bytes.TrimSpace(r.Data)
	var refs []jsonAPIRef
	switch {
	case len(data) > 0 && data[0] == '[':
		_ = json.Unmarshal(data, &refs)
	case len(data) > 0 && data[0] == '{':
		var one jsonAPIRef
		if json.Unmarshal(data, &one) == nil {
			refs = []jsonAPIRef{one}
		}
	}
	var out []string
	for _, ref := range refs {
		if ref.Type == kind && ref.ID != "" {
			out = append(out, ref.ID)
		}
	}
	return out
}

type onCallResource struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Attributes struct {
		Position string `json:"position"`
		Name     string `json:"name"`
		Email    string `json:"email"`
		Status   string `json:"status"`
	} `json:"attributes"`
	Relationships map[string]jsonAPIRelationship `json:"relationships"`
}

type resourceKey struct{ kind, id string }

// decodeIncluded returns the included resources in order and indexed by type and id.
func decodeIncluded(raw []json.RawMessage) ([]onCallResource, map[resourceKey]onCallResource) {
	var included []onCallResource
	for _, r := range raw {
		var res onCallResource
		if json.Unmarshal(r, &res) == nil {
			included = append(included, res)
		}
	}
	by := make(map[resourceKey]onCallResource, len(included))
	for _, res := range included {
		by[resourceKey{res.Type, res.ID}] = res
	}
	return included, by
}

type onCallResponders struct {
	Included []json.RawMessage `json:"included"`
}

// people follows responder → shifts → user through included; without a responder in the answer, every included user is on call.
func (r onCallResponders) people() []OnCallPerson {
	included, by := decodeIncluded(r.Included)
	var users []onCallResource
	responders := false
	for _, res := range included {
		if res.Type != "schedule_oncall_responder" {
			continue
		}
		responders = true
		if p := res.Attributes.Position; p != "" && p != "current" {
			continue
		}
		for _, shift := range res.Relationships["shifts"].ids("shifts") {
			for _, u := range by[resourceKey{"shifts", shift}].Relationships["user"].ids("users") {
				if user, ok := by[resourceKey{"users", u}]; ok {
					users = append(users, user)
				}
			}
		}
	}
	if len(users) == 0 && !responders {
		for _, res := range included {
			if res.Type == "users" {
				users = append(users, res)
			}
		}
	}
	return activePeople(users)
}

// activePeople keeps the active users with an email, once each, up to maxOnCallPeople.
func activePeople(users []onCallResource) []OnCallPerson {
	var out []OnCallPerson
	seen := map[string]bool{}
	for _, u := range users {
		email := strings.ToLower(strings.TrimSpace(u.Attributes.Email))
		status := u.Attributes.Status
		if status == "" {
			status = "active"
		}
		if email == "" || seen[email] || !strings.EqualFold(status, "active") {
			continue
		}
		seen[email] = true
		out = append(out, OnCallPerson{Name: text.TruncatePlain(u.Attributes.Name, maxOnCallName), Email: text.TruncatePlain(email, maxOnCallEmail)})
		if len(out) == maxOnCallPeople {
			break
		}
	}
	return out
}

func normalizeScheduleID(id string) (string, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !uuidRe.MatchString(id) {
		return "", errors.New("schedule_id must be the schedule's UUID, as in its Datadog link (…/on-call/schedules/<id>)")
	}
	return id, nil
}

// OnCall returns the people a Datadog On-Call schedule has on call now.
func (c *Client) OnCall(ctx context.Context, scheduleID string) ([]OnCallPerson, error) {
	id, err := normalizeScheduleID(scheduleID)
	if err != nil {
		return nil, err
	}
	params := url.Values{"include": {"responders.shifts.user"}, "filter[position]": {"current"}}
	var resp onCallResponders
	if err := c.get(ctx, "/api/v2/on-call/schedules/"+url.PathEscape(id)+"/responders", params, &resp); err != nil {
		if isForbidden(err) {
			return nil, fmt.Errorf("the Datadog application key needs the On-Call Read scope (on_call_read): %w", err)
		}
		return nil, err
	}
	return resp.people(), nil
}

func isForbidden(err error) bool {
	ae, ok := errors.AsType[*apiError](err)
	return ok && ae.status == http.StatusForbidden
}

// OnCall reports who is on call now for one On-Call schedule; with no site it answers from the first site that knows the schedule.
func (mc *MultiClient) OnCall(ctx context.Context, site, scheduleID string) (string, error) {
	id, err := normalizeScheduleID(scheduleID)
	if err != nil {
		return "", err
	}
	cs := mc.clients(site)
	if len(cs) == 0 {
		return "", fmt.Errorf("no Datadog client configured for site %q", site)
	}
	var errs []error
	for _, c := range cs {
		people, err := c.OnCall(ctx, id)
		if err != nil {
			errs = append(errs, fmt.Errorf("[%s] %w", c.SiteLabel(), err))
			continue
		}
		return FormatOnCall(id, c.SiteLabel(), people), nil
	}
	return "", errors.Join(errs...)
}

// FormatOnCall lists who a schedule has on call now, one person per line.
func FormatOnCall(scheduleID, site string, people []OnCallPerson) string {
	if len(people) == 0 {
		return fmt.Sprintf("Nobody is on call now for Datadog On-Call schedule %s (%s).", scheduleID, site)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "On call now for Datadog On-Call schedule %s (%s):", scheduleID, site)
	for _, p := range people {
		sb.WriteString("\n- " + p.String())
	}
	return sb.String()
}

func (p OnCallPerson) String() string {
	if p.Name == "" {
		return p.Email
	}
	return p.Name + " <" + p.Email + ">"
}

// TeamOnCall is who a Datadog On-Call team has on call now.
type TeamOnCall struct {
	// Responders are the people a page to the team reaches first.
	Responders []OnCallPerson
	// Escalation holds, per escalation step in order, the people that step reaches.
	Escalation [][]OnCallPerson
}

type teamOnCallResponse struct {
	Data struct {
		Relationships map[string]jsonAPIRelationship `json:"relationships"`
	} `json:"data"`
	Included []json.RawMessage `json:"included"`
}

func (r teamOnCallResponse) onCall() TeamOnCall {
	_, by := decodeIncluded(r.Included)
	users := func(rel jsonAPIRelationship) []onCallResource {
		var out []onCallResource
		for _, id := range rel.ids("users") {
			if u, ok := by[resourceKey{"users", id}]; ok {
				out = append(out, u)
			}
		}
		return out
	}
	out := TeamOnCall{Responders: activePeople(users(r.Data.Relationships["responders"]))}
	for _, step := range r.Data.Relationships["escalations"].ids("escalation_policy_steps") {
		if len(out.Escalation) == maxEscalation {
			break
		}
		out.Escalation = append(out.Escalation, activePeople(users(by[resourceKey{"escalation_policy_steps", step}].Relationships["responders"])))
	}
	return out
}

// normalizeTeam takes a team's handle, also as @oncall-<handle>, or its id, and returns it lower-cased.
func normalizeTeam(team string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(team))
	if rest, ok := strings.CutPrefix(t, "@"); ok {
		t = strings.TrimPrefix(rest, "oncall-")
	}
	if !uuidRe.MatchString(t) && !teamHandleRe.MatchString(t) {
		return "", errors.New("team must be the Datadog team's handle, as in @oncall-<handle>, or its id")
	}
	return t, nil
}

// teamID returns the id of the team a handle names; an id is returned as it is.
func (c *Client) teamID(ctx context.Context, team string) (string, error) {
	t, err := normalizeTeam(team)
	if err != nil || uuidRe.MatchString(t) {
		return t, err
	}
	var resp struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Handle string `json:"handle"`
			} `json:"attributes"`
		} `json:"data"`
	}
	params := url.Values{"filter[keyword]": {t}, "page[size]": {strconv.Itoa(teamsPageSize)}}
	if err := c.get(ctx, "/api/v2/team", params, &resp); err != nil {
		if isForbidden(err) {
			return "", fmt.Errorf("the Datadog application key needs the Teams Read scope (teams_read) to find a team by its handle; pass the team's id instead: %w", err)
		}
		return "", err
	}
	for _, d := range resp.Data {
		if strings.EqualFold(d.Attributes.Handle, t) && d.ID != "" {
			return d.ID, nil
		}
	}
	return "", fmt.Errorf("no Datadog team has the handle %q", t)
}

// TeamOnCall returns who a Datadog On-Call team, named by its handle or id, has on call now.
func (c *Client) TeamOnCall(ctx context.Context, team string) (TeamOnCall, error) {
	id, err := c.teamID(ctx, team)
	if err != nil {
		return TeamOnCall{}, err
	}
	params := url.Values{"include": {"responders,escalations.responders"}}
	var resp teamOnCallResponse
	if err := c.get(ctx, "/api/v2/on-call/teams/"+url.PathEscape(id)+"/on-call", params, &resp); err != nil {
		if isForbidden(err) {
			return TeamOnCall{}, fmt.Errorf("the Datadog application key needs the On-Call Read scope (on_call_read): %w", err)
		}
		return TeamOnCall{}, err
	}
	return resp.onCall(), nil
}

// TeamOnCall reports who is on call now for one On-Call team; with no site it answers from the first site that knows the team.
func (mc *MultiClient) TeamOnCall(ctx context.Context, site, team string) (string, error) {
	t, err := normalizeTeam(team)
	if err != nil {
		return "", err
	}
	cs := mc.clients(site)
	if len(cs) == 0 {
		return "", fmt.Errorf("no Datadog client configured for site %q", site)
	}
	var errs []error
	for _, c := range cs {
		oc, err := c.TeamOnCall(ctx, t)
		if err != nil {
			errs = append(errs, fmt.Errorf("[%s] %w", c.SiteLabel(), err))
			continue
		}
		return FormatTeamOnCall(t, c.SiteLabel(), oc), nil
	}
	return "", errors.Join(errs...)
}

// FormatTeamOnCall lists who a team has on call now, then whom each escalation step reaches.
func FormatTeamOnCall(team, site string, oc TeamOnCall) string {
	if len(oc.Responders) == 0 && !slices.ContainsFunc(oc.Escalation, func(step []OnCallPerson) bool { return len(step) > 0 }) {
		return fmt.Sprintf("Nobody is on call now for Datadog On-Call team %s (%s).", team, site)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "On call now for Datadog On-Call team %s (%s):", team, site)
	for _, p := range oc.Responders {
		sb.WriteString("\n- " + p.String())
	}
	if len(oc.Responders) == 0 {
		sb.WriteString("\n- nobody")
	}
	if len(oc.Escalation) > 0 {
		sb.WriteString("\nEscalation steps, in order:")
	}
	for i, step := range oc.Escalation {
		names := make([]string, 0, len(step))
		for _, p := range step {
			names = append(names, p.String())
		}
		if len(names) == 0 {
			names = []string{"nobody"}
		}
		fmt.Fprintf(&sb, "\n%d. %s", i+1, strings.Join(names, ", "))
	}
	return sb.String()
}
