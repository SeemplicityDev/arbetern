package commands

import (
	"context"
	"strings"

	"github.com/justmike1/arbetern/integrations/datadog"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) onCallTools() []llm.Tool {
	if h.datadogClients == nil {
		return nil
	}
	return []llm.Tool{
		functionTool(ToolDatadogGetOnCall,
			"Who is on call now in Datadog On-Call, for one schedule or one team: each person's name and email, or that nobody is. For a team it also lists whom each step of its escalation policy reaches. Use it to route work to the person on shift. Give exactly one of schedule_id (the UUID in the schedule's link, …/on-call/schedules/<id>) and team (the team's handle, as in @oncall-<handle>, or its id).",
			`{"type":"object","properties":{
				"schedule_id":{"type":"string","description":"The schedule's UUID, from its Datadog link."},
				"team":{"type":"string","description":"Instead of schedule_id: the team's handle, as in @oncall-<handle>, or the team's id."},
				"site":{"type":"string","enum":["us","eu"],"description":"Datadog site the schedule or team belongs to: 'us' (datadoghq.com) or 'eu' (datadoghq.eu). Omit to try every configured site."}
			}}`),
		functionTool(ToolDatadogCreatePage,
			"Page a team, or one person, through Datadog On-Call: the team's routing and escalation policy notify whoever is on call, as a monitor's @oncall-<handle> mention does. It wakes people up, so page only when the work calls for it, and only once for the same problem. The call is not retried on an unclear failure: check the error before paging again. Returns the page id.",
			`{"type":"object","properties":{
				"target":{"type":"string","description":"The team's handle, as in @oncall-<handle>; or a team id or user id when target_type says so."},
				"target_type":{"type":"string","enum":["team_handle","team_id","user_id"],"description":"What target is. Default team_handle."},
				"title":{"type":"string","description":"One line the responder reads first: what is wrong, and where."},
				"description":{"type":"string","description":"What was found, in a few lines, and the link to the evidence, such as the Slack thread that holds the summary."},
				"urgency":{"type":"string","enum":["high","low"],"description":"high (the default) follows the responders' high-urgency notification rules; low their low-urgency ones."},
				"tags":{"type":"array","items":{"type":"string"},"description":"Up to 20 key:value tags that group and find the page later, such as monitor_id:12345 or service:checkout."},
				"site":{"type":"string","enum":["us","eu"],"description":"Datadog site the target belongs to: 'us' (datadoghq.com) or 'eu' (datadoghq.eu). Required when more than one site is configured: a page goes to one site only."}
			},"required":["target","title"]}`),
	}
}

func (h *GeneralHandler) executeOnCallTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	if name != ToolDatadogGetOnCall && name != ToolDatadogCreatePage {
		return "", false
	}
	if h.datadogClients == nil {
		return "Error: Datadog is not configured in this deployment, so the call was not attempted.", true
	}
	if name == ToolDatadogCreatePage {
		return h.createPage(ctx, userID, channelID, argsJSON), true
	}
	args, errMsg := parseToolArgs[struct {
		ScheduleID string `json:"schedule_id"`
		Team       string `json:"team"`
		Site       string `json:"site"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg, true
	}
	schedule, team := strings.TrimSpace(args.ScheduleID), strings.TrimSpace(args.Team)
	if (schedule == "") == (team == "") {
		return "Error: give exactly one of schedule_id and team.", true
	}
	var out string
	var err error
	if team != "" {
		out, err = h.datadogClients.TeamOnCall(ctx, args.Site, team)
	} else {
		out, err = h.datadogClients.OnCall(ctx, args.Site, schedule)
	}
	if err != nil {
		return integrationToolErr(integrationDatadog, "reading who is on call", userID, channelID, err), true
	}
	callLogger(userID, channelID).Info("an on-call tool answered", logs.ToolAttr(name), logs.SiteAttr(args.Site), teamGivenAttr(team != ""))
	return out, true
}

func (h *GeneralHandler) createPage(ctx context.Context, userID, channelID, argsJSON string) string {
	args, errMsg := parseToolArgs[struct {
		Target      string   `json:"target"`
		TargetType  string   `json:"target_type"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Urgency     string   `json:"urgency"`
		Tags        []string `json:"tags"`
		Site        string   `json:"site"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg
	}
	out, err := h.datadogClients.CreatePage(ctx, args.Site, datadog.Page{
		TargetType: args.TargetType, Target: args.Target, Title: args.Title,
		Description: h.mark(userID).SignText(args.Description), Urgency: args.Urgency, Tags: args.Tags,
	})
	if err != nil {
		return integrationToolErr(integrationDatadog, "paging through Datadog On-Call", userID, channelID, err)
	}
	callLogger(userID, channelID).Info("a page was created", logs.ToolAttr(ToolDatadogCreatePage), logs.DetailAttr(out))
	return out
}
