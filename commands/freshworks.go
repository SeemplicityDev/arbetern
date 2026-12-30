package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/freshworks"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/llm"
)

// Freshdesk refuses a ticket whose attachments add up to more.
const freshdeskAttachmentLimit = 20 << 20

func (h *GeneralHandler) freshworksTools() []llm.Tool {
	var tools []llm.Tool
	// Each Freshworks product advertises its tools only when its own sub-client is configured.
	if h.freshworksClient != nil {
		if h.freshworksClient.Desk.Ready() {
			tools = append(tools,
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshdeskListTickets,
						Description: "List recent Freshdesk support tickets, newest-updated first. Optionally filter to tickets updated on or after a timestamp, or to tickets requested by a specific customer email. Returns ticket ID, subject, status, priority and last-updated time. Use for questions like 'show recent support tickets' or 'tickets from bob@customer.com'. To find tickets ASSIGNED to a support agent (e.g. 'tickets on my name'), first call freshdesk_find_agent to get the agent_id, then freshdesk_search_tickets with query 'agent_id:<id>'.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"updated_since":{"type":"string","description":"Optional RFC3339 timestamp (e.g. 2026-02-01T00:00:00Z). Only tickets updated on or after this instant are returned."},
								"requester_email":{"type":"string","description":"Optional. Only tickets REQUESTED by this contact/customer email are returned. This is the requester, not the assigned agent."},
								"page":{"type":"integer","description":"1-based page number. Omit for the first page."},
								"per_page":{"type":"integer","description":"Results per page, 1..50 (default 20). Keep this small — only the first 20 are rendered, so pulling more just wastes context."}
							}
						}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshdeskGetTicket,
						Description: "Get a single Freshdesk ticket by its numeric ID, including its full description, its requester's company, the custom fields that hold a value (cf_ names, such as a customer name field) and (optionally) its conversation thread of replies and private notes. Use after freshdesk_list_tickets or freshdesk_search_tickets to drill into a ticket.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"ticket_id":{"type":"integer","description":"Numeric Freshdesk ticket ID."},
								"include_conversations":{"type":"boolean","description":"When true, embed the ticket's replies and notes. Defaults to true."}
							},
							"required":["ticket_id"]
						}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshdeskSearchTickets,
						Description: "Search Freshdesk tickets using the Freshdesk filter query syntax, e.g. \"priority:4 AND status:2\" for urgent open tickets, or \"agent_id:123\" or \"tag:'escalated'\". Do NOT wrap the query in quotes yourself. ONLY these fields are valid: status, priority, type, tag, agent_id, group_id, company_id, created_at, updated_at, due_by, fr_due_by, plus CUSTOM fields as cf_<name>. Free-text search and fields like 'company', 'subject', 'description', 'email' or 'name' are NOT supported and return HTTP 400 — do not guess them. To scope tickets to a customer, the reliable way is a customer custom field: call freshdesk_list_ticket_fields to get its exact cf_<name> (e.g. a 'Customer Name' field → cf_customer_name), then query cf_<name>:'<Customer>'. Alternatively use a numeric company_id ('company_id:<id>'), or freshdesk_list_tickets with an exact requester email. Returns matching tickets with status and priority. The syntax has NO negation operator: to skip tickets carrying a tag, pass exclude_tags rather than trying to write NOT into the query.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"query":{"type":"string","description":"Freshdesk filter query, e.g. 'priority:4 AND status:2', 'company_id:1234', or a custom-field scope like \"cf_customer_name:'Acme'\". Valid fields ONLY: status, priority, type, tag, agent_id, group_id, company_id, created_at, updated_at, due_by, fr_due_by, cf_<custom>. No free-text; no 'company'/'subject'/'email'/'name' fields."},
								"page":{"type":"integer","description":"1-based result page, 1..10 (30 matches per page). Omit for the first page; use it to walk a backlog larger than one page."},
								"exclude_tags":{"type":"array","items":{"type":"string"},"description":"Optional. Drop matched tickets carrying any of these tags (case-insensitive). This is the only way to express 'does NOT have tag X' — e.g. exclude the marker tag freshdesk_add_tags writes once a ticket has been processed, so a recurring job only sees unprocessed tickets."}
							},
							"required":["query"]
						}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshdeskFindAgent,
						Description: "Resolve a Freshdesk support agent by email or name and return their numeric agent_id. Use this first when asked for tickets ASSIGNED to a person (e.g. 'tickets on my name' / 'tickets assigned to Jane'), then pass the agent_id into freshdesk_search_tickets as query 'agent_id:<id>'. Email is the reliable key; name does a case-insensitive substring match.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"email":{"type":"string","description":"Agent email address (preferred, exact match)."},
								"name":{"type":"string","description":"Agent full or partial name (case-insensitive substring match). Used only when email is not provided."}
							}
						}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshdeskListTicketFields,
						Description: "List Freshdesk ticket fields (system + custom). Use this to discover the exact cf_<name> key for a custom attribute (e.g. a 'Customer Name' field) so you can scope a ticket search with freshdesk_search_tickets query cf_<name>:'<value>'. Takes no arguments.",
						Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshdeskAddNote,
						Description: "Add a PRIVATE note to a Freshdesk ticket. The note is internal: it is visible to Freshdesk agents only, is never shown to the requester, and sends the customer no email or notification. Use it to record an analysis, assessment or triage outcome on the ticket itself. Pass plain text — line breaks are preserved. There is no public-reply tool, so this can never answer the customer.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"ticket_id":{"type":"integer","description":"Numeric Freshdesk ticket ID."},
								"body":{"type":"string","description":"Note text. Plain text, line breaks preserved. Include the references (ticket keys, document names, code paths) that back any conclusion you state."},
								` + attachmentsParam("Each is attached to the note, which stays private. Freshdesk takes 20 MB of attachments a ticket.") + `
							},
							"required":["ticket_id","body"]
						}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshdeskAddTags,
						Description: "Add tags to a Freshdesk ticket, keeping the tags it already carries. Tags are case-insensitive; adding one that is already present writes nothing and says so. That makes a tag a reliable processed-once marker for a recurring job: tag the ticket AFTER the work on it succeeded, then pass the same tag as exclude_tags to freshdesk_search_tickets on the next run to skip it. Tag last — a ticket left untagged is simply picked up again.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"ticket_id":{"type":"integer","description":"Numeric Freshdesk ticket ID."},
								"tags":{"type":"array","items":{"type":"string"},"description":"Tags to add. Existing tags are preserved."}
							},
							"required":["ticket_id","tags"]
						}`),
					},
				},
			)
		}
		if h.freshworksClient.Chat.Ready() {
			tools = append(tools,
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshchatGetConversation,
						Description: "Get a Freshchat conversation header by its conversation ID (status, channel, assigned agent, and any inline messages). Use freshchat_get_conversation_messages to read the full message thread.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"conversation_id":{"type":"string","description":"Freshchat conversation ID."}
							},
							"required":["conversation_id"]
						}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshchatGetConversationMessages,
						Description: "Get the messages in a Freshchat conversation by conversation ID. Returns each message's actor (user/agent/system), timestamp and text. Use to read what was said in a live-chat conversation.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"conversation_id":{"type":"string","description":"Freshchat conversation ID."},
								"page":{"type":"integer","description":"1-based page of messages. Omit for the first page."}
							},
							"required":["conversation_id"]
						}`),
					},
				},
			)
		}
		if h.freshworksClient.CRM.Ready() {
			tools = append(tools,
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshworksCRMSearch,
						Description: "Search the Freshworks CRM (Freshsales) for contacts, deals and accounts matching a term (name, email, company, etc.). Returns each hit's name, type and ID. Use the returned IDs with freshworks_crm_get_contact or freshworks_crm_get_deal to fetch details.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"query":{"type":"string","description":"Search term, e.g. a person's name, email, or company."},
								"entities":{"type":"array","items":{"type":"string"},"description":"Optional record types to search: contact, deal, sales_account, user, lead. Defaults to contact, deal and sales_account."}
							},
							"required":["query"]
						}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshworksCRMGetContact,
						Description: "Get a Freshworks CRM contact by its numeric ID (name, title, email, phone, location). Use after freshworks_crm_search.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"contact_id":{"type":"integer","description":"Numeric CRM contact ID."}
							},
							"required":["contact_id"]
						}`),
					},
				},
				llm.Tool{
					Type: "function",
					Function: llm.ToolFunction{
						Name:        ToolFreshworksCRMGetDeal,
						Description: "Get a Freshworks CRM deal/opportunity by its numeric ID (name, amount, stage, probability, expected/closed dates). Use after freshworks_crm_search.",
						Parameters: json.RawMessage(`{
							"type":"object",
							"properties":{
								"deal_id":{"type":"integer","description":"Numeric CRM deal ID."}
							},
							"required":["deal_id"]
						}`),
					},
				},
			)
		}
	}
	return tools
}

func (h *GeneralHandler) executeFreshworksTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolFreshdeskListTickets:
		if h.freshworksClient == nil || !h.freshworksClient.Desk.Ready() {
			return "Error: Freshdesk integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			UpdatedSince   string `json:"updated_since"`
			RequesterEmail string `json:"requester_email"`
			Page           int    `json:"page"`
			PerPage        int    `json:"per_page"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		tickets, err := h.freshworksClient.Desk.ListTickets(ctx, args.UpdatedSince, args.RequesterEmail, args.Page, args.PerPage)
		if err != nil {
			return fmt.Sprintf("Error listing Freshdesk tickets: %v", err), true
		}
		callLogger(userID, channelID).Info("listed Freshdesk tickets", logs.CountAttr(len(tickets)))
		return freshworks.FormatTicketList(tickets, "Freshdesk tickets"), true

	case ToolFreshdeskGetTicket:
		if h.freshworksClient == nil || !h.freshworksClient.Desk.Ready() {
			return "Error: Freshdesk integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			TicketID             int64 `json:"ticket_id"`
			IncludeConversations *bool `json:"include_conversations"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.TicketID <= 0 {
			return "Error: ticket_id is required.", true
		}
		include := []string{"company"}
		if args.IncludeConversations == nil || *args.IncludeConversations {
			include = append(include, "conversations")
		}
		ticket, err := h.freshworksClient.Desk.GetTicket(ctx, args.TicketID, include...)
		if err != nil {
			return fmt.Sprintf("Error fetching Freshdesk ticket: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a Freshdesk ticket", logs.TicketAttr(fmt.Sprint(args.TicketID)))
		return freshworks.FormatTicket(ticket), true

	case ToolFreshdeskSearchTickets:
		if h.freshworksClient == nil || !h.freshworksClient.Desk.Ready() {
			return "Error: Freshdesk integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			Query       string   `json:"query"`
			Page        int      `json:"page"`
			ExcludeTags []string `json:"exclude_tags"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.Query) == "" {
			return "Error: query is required.", true
		}
		opts := freshworks.TicketSearchOpts{Page: args.Page, ExcludeTags: args.ExcludeTags}
		tickets, total, err := h.freshworksClient.Desk.SearchTickets(ctx, args.Query, opts)
		if err != nil {
			return fmt.Sprintf("Error searching Freshdesk tickets: %v", err), true
		}
		callLogger(userID, channelID).Info("searched Freshdesk tickets", logs.QueryAttr(args.Query), logs.PageNumberAttr(args.Page), excludedTagsAttr(len(args.ExcludeTags)), keptAttr(len(tickets)), logs.CountAttr(total))
		header := fmt.Sprintf("Freshdesk search (%d total)", total)
		if len(args.ExcludeTags) > 0 {
			header = fmt.Sprintf("Freshdesk search (%d of %d total after excluding %s)",
				len(tickets), total, strings.Join(args.ExcludeTags, ", "))
		}
		return freshworks.FormatTicketList(tickets, header), true

	case ToolFreshdeskFindAgent:
		if h.freshworksClient == nil || !h.freshworksClient.Desk.Ready() {
			return "Error: Freshdesk integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.Email) == "" && strings.TrimSpace(args.Name) == "" {
			return "Error: email or name is required.", true
		}
		agents, err := h.freshworksClient.Desk.FindAgents(ctx, args.Email, args.Name)
		if err != nil {
			return fmt.Sprintf("Error finding Freshdesk agent: %v", err), true
		}
		callLogger(userID, channelID).Info("looked for a Freshdesk agent", logs.CountAttr(len(agents)))
		return freshworks.FormatAgents(agents), true

	case ToolFreshdeskListTicketFields:
		if h.freshworksClient == nil || !h.freshworksClient.Desk.Ready() {
			return "Error: Freshdesk integration is not connected.", true
		}
		fields, err := h.freshworksClient.Desk.ListTicketFields(ctx)
		if err != nil {
			return fmt.Sprintf("Error listing Freshdesk ticket fields: %v", err), true
		}
		callLogger(userID, channelID).Info("listed Freshdesk ticket fields", logs.CountAttr(len(fields)))
		return freshworks.FormatTicketFields(fields), true

	case ToolFreshdeskAddNote:
		if h.freshworksClient == nil || !h.freshworksClient.Desk.Ready() {
			return "Error: Freshdesk integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			TicketID    int64    `json:"ticket_id"`
			Body        string   `json:"body"`
			Attachments []string `json:"attachments"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.TicketID <= 0 {
			return "Error: ticket_id is required. Nothing was written.", true
		}
		if strings.TrimSpace(args.Body) == "" {
			return "Error: body is required. Nothing was written.", true
		}
		files, errMsg := h.pickFiles(ctx, args.Attachments)
		if errMsg != "" {
			return errMsg, true
		}
		if size := totalSize(files); size > freshdeskAttachmentLimit {
			return fmt.Sprintf("Error: Freshdesk takes %s of attachments a ticket, and these are %s. Attach fewer or smaller files. Nothing was written.", text.Bytes(freshdeskAttachmentLimit), text.Bytes(size)), true
		}
		var note *freshworks.TicketConversation
		err := h.sendFiles(ctx, files, func(out []httpx.File) (err error) {
			note, err = h.freshworksClient.Desk.AddPrivateNote(ctx, args.TicketID, args.Body, h.mark(userID), out...)
			return err
		})
		if err != nil {
			return fmt.Sprintf("Error adding note to Freshdesk ticket #%d: %v", args.TicketID, err), true
		}
		callLogger(userID, channelID).Info("added a note to a Freshdesk ticket", logs.TicketAttr(fmt.Sprint(args.TicketID)), noteAttr(fmt.Sprint(note.ID)), logs.CountAttr(len(files)))
		if len(files) > 0 {
			return freshworks.FormatNoteAdded(args.TicketID, note) + " Attached: " + fileSummary(files) + ".", true
		}
		return freshworks.FormatNoteAdded(args.TicketID, note), true

	case ToolFreshdeskAddTags:
		if h.freshworksClient == nil || !h.freshworksClient.Desk.Ready() {
			return "Error: Freshdesk integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			TicketID int64    `json:"ticket_id"`
			Tags     []string `json:"tags"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.TicketID <= 0 {
			return "Error: ticket_id is required. Nothing was written.", true
		}
		if len(args.Tags) == 0 {
			return "Error: tags is required. Nothing was written.", true
		}
		tags, changed, err := h.freshworksClient.Desk.AddTags(ctx, args.TicketID, args.Tags)
		if err != nil {
			return fmt.Sprintf("Error tagging Freshdesk ticket #%d: %v", args.TicketID, err), true
		}
		callLogger(userID, channelID).Info("added tags to a Freshdesk ticket", logs.TicketAttr(fmt.Sprint(args.TicketID)), tagsAttr(args.Tags), changedAttr(changed))
		return freshworks.FormatTagsAdded(args.TicketID, tags, changed), true

	case ToolFreshchatGetConversation:
		if h.freshworksClient == nil || !h.freshworksClient.Chat.Ready() {
			return "Error: Freshchat integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			ConversationID string `json:"conversation_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.ConversationID) == "" {
			return "Error: conversation_id is required.", true
		}
		conv, err := h.freshworksClient.Chat.GetConversation(ctx, args.ConversationID)
		if err != nil {
			return fmt.Sprintf("Error fetching Freshchat conversation: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a Freshchat conversation", logs.ConversationAttr(args.ConversationID))
		return freshworks.FormatChatConversation(conv), true

	case ToolFreshchatGetConversationMessages:
		if h.freshworksClient == nil || !h.freshworksClient.Chat.Ready() {
			return "Error: Freshchat integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			ConversationID string `json:"conversation_id"`
			Page           int    `json:"page"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.ConversationID) == "" {
			return "Error: conversation_id is required.", true
		}
		msgs, err := h.freshworksClient.Chat.GetConversationMessages(ctx, args.ConversationID, args.Page)
		if err != nil {
			return fmt.Sprintf("Error fetching Freshchat messages: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched the messages of a Freshchat conversation", logs.ConversationAttr(args.ConversationID), logs.CountAttr(len(msgs)))
		return freshworks.FormatChatMessages(args.ConversationID, msgs), true

	case ToolFreshworksCRMSearch:
		if h.freshworksClient == nil || !h.freshworksClient.CRM.Ready() {
			return "Error: Freshworks CRM integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			Query    string   `json:"query"`
			Entities []string `json:"entities"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.Query) == "" {
			return "Error: query is required.", true
		}
		results, err := h.freshworksClient.CRM.Search(ctx, args.Query, args.Entities)
		if err != nil {
			return fmt.Sprintf("Error searching Freshworks CRM: %v", err), true
		}
		callLogger(userID, channelID).Info("searched the Freshworks CRM", logs.QueryAttr(args.Query), logs.CountAttr(len(results)))
		return freshworks.FormatCRMSearch(args.Query, results), true

	case ToolFreshworksCRMGetContact:
		if h.freshworksClient == nil || !h.freshworksClient.CRM.Ready() {
			return "Error: Freshworks CRM integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			ContactID int64 `json:"contact_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.ContactID <= 0 {
			return "Error: contact_id is required.", true
		}
		contact, err := h.freshworksClient.CRM.GetContact(ctx, args.ContactID)
		if err != nil {
			return fmt.Sprintf("Error fetching Freshworks CRM contact: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a Freshworks CRM contact", contactAttr(fmt.Sprint(args.ContactID)))
		return freshworks.FormatCRMContact(contact), true

	case ToolFreshworksCRMGetDeal:
		if h.freshworksClient == nil || !h.freshworksClient.CRM.Ready() {
			return "Error: Freshworks CRM integration is not connected.", true
		}
		args, errMsg := parseToolArgs[struct {
			DealID int64 `json:"deal_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.DealID <= 0 {
			return "Error: deal_id is required.", true
		}
		deal, err := h.freshworksClient.CRM.GetDeal(ctx, args.DealID)
		if err != nil {
			return fmt.Sprintf("Error fetching Freshworks CRM deal: %v", err), true
		}
		callLogger(userID, channelID).Info("fetched a Freshworks CRM deal", dealAttr(fmt.Sprint(args.DealID)))
		return freshworks.FormatCRMDeal(deal), true

	default:
		return "", false
	}
}
