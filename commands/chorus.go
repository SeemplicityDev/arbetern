package commands

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/justmike1/arbetern/integrations/chorus"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) chorusTools() []llm.Tool {
	var tools []llm.Tool
	if h.chorusClient != nil && h.chorusClient.Ready() {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolChorusListConversations,
				Description: "List Chorus conversations (meetings, calls, recordings, emails) matching optional filters. This is the primary tool for ANY Chorus query — listings, deal data, engagement activity, participant searches, etc. Returns summaries with meeting notes, action items, participants, trackers, and opportunity info. Dates use ISO-8601 (e.g. '2026-02-01T00:00:00Z'). Optimize which params you pass based on the user's request.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"min_date":{"type":"string","description":"Start of date range (ISO-8601)"},
						"max_date":{"type":"string","description":"End of date range (ISO-8601)"},
						"min_duration":{"type":"number","description":"Minimum meeting duration in seconds"},
						"max_duration":{"type":"number","description":"Maximum meeting duration in seconds"},
						"engagement_type":{"type":"string","description":"Type of engagement (e.g. 'dialer')"},
						"content_type":{"type":"string","description":"Content type filter (e.g. 'email_opened')"},
						"participants_email":{"type":"string","description":"Filter by participant email address"},
						"user_id":{"type":"string","description":"Comma-separated owner User ID(s)"},
						"team_id":{"type":"string","description":"Comma-separated Team ID(s) for engagement owner"},
						"engagement_id":{"type":"string","description":"Comma-separated engagement IDs to fetch specific records"},
						"with_trackers":{"type":"boolean","description":"Return tracker information with results (default false)"},
						"disposition_connected":{"type":"boolean","description":"Filter for connected calls only"},
						"disposition_voicemail":{"type":"boolean","description":"Filter for voicemail calls only"}
					}
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolChorusGetConversation,
				Description: "Get full details for a specific Chorus conversation by its ID. Returns recording analytics, deal info, account, participants with roles/titles, trackers, action items, metrics, and summary. Use this after chorus_list_conversations to drill into a specific call.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"conversation_id":{"type":"string","description":"Chorus conversation ID (from chorus_list_conversations results)"}
					},
					"required":["conversation_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolChorusCreateSalesQualification,
				Description: "Extract Sales Qualification Framework data (e.g. MEDDIC) from a Chorus call transcript by recording ID. This triggers AI analysis of the recording and returns structured qualification fields with supporting quotes. Use this when the user wants to analyze a call for sales qualification criteria.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"recording_id":{"type":"string","description":"Chorus recording/conversation ID to analyze"}
					},
					"required":["recording_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolChorusGetSalesQualification,
				Description: "Retrieve a previously extracted Sales Qualification Framework analysis by recording ID. Returns MEDDIC (or other framework) fields, supporting quotes, meeting notes, and next steps. Use this to check if a qualification analysis already exists before creating a new one.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"recording_id":{"type":"string","description":"Chorus recording/conversation ID"}
					},
					"required":["recording_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolChorusWritebackCRM,
				Description: "Write sales-qualification-derived field updates back to the CRM (e.g. Salesforce). Updates opportunity fields based on insights extracted from Chorus call analysis. Use this after reviewing sales qualification data to push updates to CRM records.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"meeting_id":{"type":"string","description":"Chorus meeting/recording ID that the CRM changes are derived from"},
						"opportunity_id":{"type":"string","description":"CRM opportunity ID to update"},
						"object_type":{"type":"string","description":"CRM object type (default: Opportunity)","enum":["Opportunity"]},
						"crm_changes":{"type":"array","description":"Array of field changes to write back","items":{"type":"object","properties":{"field_name":{"type":"string"},"new_value":{"type":"string"},"previous_value":{"type":"string"}},"required":["field_name","new_value"]}}
					},
					"required":["meeting_id","opportunity_id","crm_changes"]
				}`),
			},
		})
	}
	return tools
}

func (h *GeneralHandler) executeChorusTool(_ context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolChorusListConversations:
		if errMsg := requireReady("Chorus", h.chorusClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			MinDate              string  `json:"min_date"`
			MaxDate              string  `json:"max_date"`
			MinDuration          float64 `json:"min_duration"`
			MaxDuration          float64 `json:"max_duration"`
			EngagementType       string  `json:"engagement_type"`
			ContentType          string  `json:"content_type"`
			ParticipantsEmail    string  `json:"participants_email"`
			UserID               string  `json:"user_id"`
			TeamID               string  `json:"team_id"`
			EngagementID         string  `json:"engagement_id"`
			WithTrackers         bool    `json:"with_trackers"`
			DispositionConnected bool    `json:"disposition_connected"`
			DispositionVoicemail bool    `json:"disposition_voicemail"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		engagements, err := h.chorusClient.ListEngagements(chorus.EngagementFilter{
			MinDate:              args.MinDate,
			MaxDate:              args.MaxDate,
			MinDuration:          args.MinDuration,
			MaxDuration:          args.MaxDuration,
			EngagementType:       args.EngagementType,
			ContentType:          args.ContentType,
			ParticipantsEmail:    args.ParticipantsEmail,
			UserID:               args.UserID,
			TeamID:               args.TeamID,
			EngagementID:         args.EngagementID,
			WithTrackers:         args.WithTrackers,
			DispositionConnected: args.DispositionConnected,
			DispositionVoicemail: args.DispositionVoicemail,
		})
		if err != nil {
			return fmt.Sprintf("Error listing Chorus conversations: %v", err), true
		}
		if len(engagements) == 0 {
			return "No Chorus conversations found matching the filter.", true
		}
		callLogger(userID, channelID).Info("listed Chorus conversations", logs.CountAttr(len(engagements)))
		return chorus.FormatEngagements(engagements), true

	case ToolChorusGetConversation:
		if errMsg := requireReady("Chorus", h.chorusClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			ConversationID string `json:"conversation_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.ConversationID == "" {
			return "Error: conversation_id is required.", true
		}
		conv, err := h.chorusClient.GetConversation(args.ConversationID)
		if err != nil {
			return fmt.Sprintf("Error fetching Chorus conversation: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a Chorus conversation", logs.ConversationAttr(args.ConversationID), logs.NameAttr(conv.Attributes.Name))
		return chorus.FormatConversation(conv), true

	case ToolChorusCreateSalesQualification:
		if errMsg := requireReady("Chorus", h.chorusClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			RecordingID string `json:"recording_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.RecordingID == "" {
			return "Error: recording_id is required.", true
		}
		sq, err := h.chorusClient.CreateSalesQualification(args.RecordingID)
		if err != nil {
			return fmt.Sprintf("Error creating sales qualification: %v", err), true
		}
		callLogger(userID, channelID).Info("created a sales qualification", logs.RecordingAttr(args.RecordingID))
		return chorus.FormatSalesQualification(sq), true

	case ToolChorusGetSalesQualification:
		if errMsg := requireReady("Chorus", h.chorusClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			RecordingID string `json:"recording_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.RecordingID == "" {
			return "Error: recording_id is required.", true
		}
		sq, err := h.chorusClient.GetSalesQualification(args.RecordingID)
		if err != nil {
			return fmt.Sprintf("Error fetching sales qualification: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a sales qualification", logs.RecordingAttr(args.RecordingID))
		return chorus.FormatSalesQualification(sq), true

	case ToolChorusWritebackCRM:
		if errMsg := requireReady("Chorus", h.chorusClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			MeetingID     string `json:"meeting_id"`
			OpportunityID string `json:"opportunity_id"`
			ObjectType    string `json:"object_type"`
			CRMChanges    []struct {
				FieldName     string `json:"field_name"`
				NewValue      string `json:"new_value"`
				PreviousValue string `json:"previous_value"`
			} `json:"crm_changes"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.MeetingID == "" || args.OpportunityID == "" || len(args.CRMChanges) == 0 {
			return "Error: meeting_id, opportunity_id, and at least one crm_changes entry are required.", true
		}
		if args.ObjectType == "" {
			args.ObjectType = "Opportunity"
		}
		changes := make([]chorus.CRMChange, len(args.CRMChanges))
		for i, ch := range args.CRMChanges {
			changes[i] = chorus.CRMChange{
				FieldName:     ch.FieldName,
				NewValue:      ch.NewValue,
				PreviousValue: ch.PreviousValue,
			}
		}
		if err := h.chorusClient.WritebackCRM(args.MeetingID, args.ObjectType, args.OpportunityID, changes); err != nil {
			return fmt.Sprintf("Error writing back CRM fields: %v", err), true
		}
		callLogger(userID, channelID).Info("wrote CRM changes back from a meeting", logs.CountAttr(len(changes)), logs.MeetingAttr(args.MeetingID))
		return fmt.Sprintf("Successfully wrote %d CRM field update(s) for opportunity %s from meeting %s.", len(changes), args.OpportunityID, args.MeetingID), true

	default:
		return "", false
	}
}
