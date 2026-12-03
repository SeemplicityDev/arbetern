package commands

import (
	"context"
	"log"

	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) onCallTools() []llm.Tool {
	if h.datadogClients == nil {
		return nil
	}
	return []llm.Tool{functionTool(ToolDatadogGetOnCall,
		"Who is on call now for one Datadog On-Call schedule: each person's name and email, or that nobody is. Use it to route work to the person on shift. The schedule id is the UUID in the schedule's Datadog link (…/on-call/schedules/<id>).",
		`{"type":"object","properties":{
			"schedule_id":{"type":"string","description":"The schedule's UUID, from its Datadog link."},
			"site":{"type":"string","enum":["us","eu"],"description":"Datadog site the schedule belongs to: 'us' (datadoghq.com) or 'eu' (datadoghq.eu). Omit to try every configured site."}
		},"required":["schedule_id"]}`)}
}

func (h *GeneralHandler) executeOnCallTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	if name != ToolDatadogGetOnCall {
		return "", false
	}
	if h.datadogClients == nil {
		return "Error: Datadog is not configured in this deployment, so the call was not attempted.", true
	}
	args, errMsg := parseToolArgs[struct {
		ScheduleID string `json:"schedule_id"`
		Site       string `json:"site"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg, true
	}
	out, err := h.datadogClients.OnCall(ctx, args.Site, args.ScheduleID)
	if err != nil {
		return integrationToolErr(integrationDatadog, "reading who is on call", userID, channelID, err), true
	}
	log.Printf("[user=%s channel=%s] %s (site=%s)", userID, channelID, name, args.Site)
	return out, true
}
