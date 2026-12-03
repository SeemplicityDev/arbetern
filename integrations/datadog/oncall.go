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
	"strings"

	"github.com/justmike1/arbetern/internal/text"
)

const (
	maxOnCallPeople = 10
	maxOnCallName   = 100
	maxOnCallEmail  = 200
)

var scheduleIDRe = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// OnCallPerson is one person a Datadog On-Call schedule has on call.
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

type onCallResponders struct {
	Included []json.RawMessage `json:"included"`
}

// people follows responder → shifts → user through included; without a responder in the answer, every included user is on call.
func (r onCallResponders) people() []OnCallPerson {
	var included []onCallResource
	for _, raw := range r.Included {
		var res onCallResource
		if json.Unmarshal(raw, &res) == nil {
			included = append(included, res)
		}
	}
	type key struct{ kind, id string }
	by := make(map[key]onCallResource, len(included))
	for _, res := range included {
		by[key{res.Type, res.ID}] = res
	}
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
			for _, u := range by[key{"shifts", shift}].Relationships["user"].ids("users") {
				if user, ok := by[key{"users", u}]; ok {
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
	if !scheduleIDRe.MatchString(id) {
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
		if ae, ok := errors.AsType[*apiError](err); ok && ae.status == http.StatusForbidden {
			return nil, fmt.Errorf("the Datadog application key needs the On-Call Read scope (on_call_read): %w", err)
		}
		return nil, err
	}
	return resp.people(), nil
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
		if p.Name == "" {
			fmt.Fprintf(&sb, "\n- %s", p.Email)
			continue
		}
		fmt.Fprintf(&sb, "\n- %s <%s>", p.Name, p.Email)
	}
	return sb.String()
}
