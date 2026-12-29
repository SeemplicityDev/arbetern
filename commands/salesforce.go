package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/salesforce"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) salesforceTools() []llm.Tool {
	var tools []llm.Tool
	if h.sfClient != nil && h.sfClient.Ready() {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSalesforceQuery,
				Description: "Execute a SOQL query against Salesforce. Use this to query Accounts, Opportunities, Contacts, and other Salesforce objects. Returns structured records. SOQL is similar to SQL but queries Salesforce objects. IMPORTANT: Use relationship fields for joins (e.g. Account.Name on Opportunity, Owner.Name). Date literals like NEXT_N_DAYS:90, LAST_N_DAYS:30, TODAY, THIS_QUARTER are very useful. Always include Id in SELECT. Limit results to avoid large payloads (default LIMIT 50). Example queries:\n- Renewals in next 90 days: SELECT Id, Name, Account.Name, StageName, CloseDate, Amount, Owner.Name FROM Opportunity WHERE CloseDate = NEXT_N_DAYS:90 AND StageName != 'Closed Won' AND StageName != 'Closed Lost' AND Type = 'Renewal' ORDER BY CloseDate ASC\n- Account details: SELECT Id, Name, Type, Industry, Owner.Name, Website FROM Account WHERE Name LIKE '%CustomerName%'\n- Contacts for account: SELECT Id, Name, Email, Title, Phone, Account.Name FROM Contact WHERE Account.Name LIKE '%CustomerName%'",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"soql":{"type":"string","description":"SOQL query string. Must include Id in SELECT. Use relationship fields for joins (e.g. Account.Name). Use date literals like NEXT_N_DAYS:90, TODAY. Add LIMIT clause to control result size."}
					},
					"required":["soql"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSalesforceDescribe,
				Description: "Describe a Salesforce object to discover its available fields, types, and labels. Use this when you need to explore object schema before writing a SOQL query — e.g., to find the correct field name for renewal date, health score, or custom fields. Common objects: Account, Opportunity, Contact, Case, Lead, Task, Event.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"object_name":{"type":"string","description":"Salesforce object API name (e.g. 'Account', 'Opportunity', 'Contact', 'Case')"}
					},
					"required":["object_name"]
				}`),
			},
		})
	}
	return tools
}

func (h *GeneralHandler) executeSalesforceTool(_ context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolSalesforceQuery:
		if errMsg := requireReady("Salesforce", h.sfClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			SOQL string `json:"soql"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.SOQL == "" {
			return "Error: soql is required.", true
		}
		callLogger(userID, channelID).Info("running a SOQL query", logs.QueryAttr(args.SOQL))
		result, err := h.sfClient.Query(args.SOQL)
		if err != nil {
			return fmt.Sprintf("Error executing SOQL query: %v", err), true
		}
		if len(result.Records) == 0 {
			return fmt.Sprintf("No records found for query: %s", args.SOQL), true
		}
		// Auto-detect object type and format accordingly.
		soqlUpper := strings.ToUpper(args.SOQL)
		switch {
		case strings.Contains(soqlUpper, "FROM OPPORTUNITY"):
			opps := salesforce.ParseOpportunities(result.Records)
			callLogger(userID, channelID).Info("the SOQL query answered", logs.KindAttr("opportunities"), logs.CountAttr(len(opps)))
			return salesforce.FormatOpportunities(opps), true
		case strings.Contains(soqlUpper, "FROM ACCOUNT"):
			accounts := salesforce.ParseAccounts(result.Records)
			callLogger(userID, channelID).Info("the SOQL query answered", logs.KindAttr("accounts"), logs.CountAttr(len(accounts)))
			return salesforce.FormatAccounts(accounts), true
		case strings.Contains(soqlUpper, "FROM CONTACT"):
			contacts := salesforce.ParseContacts(result.Records)
			callLogger(userID, channelID).Info("the SOQL query answered", logs.KindAttr("contacts"), logs.CountAttr(len(contacts)))
			return salesforce.FormatContacts(contacts), true
		default:
			// Generic JSON output for other objects.
			raw, _ := json.MarshalIndent(result.Records, "", "  ")
			output := string(raw)
			if len(output) > 8000 {
				output = text.TruncatePlain(output, 8000) + "\n... (truncated)"
			}
			callLogger(userID, channelID).Info("the SOQL query answered", logs.KindAttr("records"), logs.CountAttr(result.TotalSize))
			return fmt.Sprintf("Query returned %d record(s):\n```\n%s\n```", result.TotalSize, output), true
		}

	case ToolSalesforceDescribe:
		if errMsg := requireReady("Salesforce", h.sfClient); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			ObjectName string `json:"object_name"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.ObjectName == "" {
			return "Error: object_name is required.", true
		}
		desc, err := h.sfClient.Describe(args.ObjectName)
		if err != nil {
			return fmt.Sprintf("Error describing %s: %v", args.ObjectName, err), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "*%s* (%s) — %d fields:\n\n", desc.Label, desc.Name, len(desc.Fields))
		// Show only the most useful fields (skip internal/system fields).
		shown := 0
		for _, f := range desc.Fields {
			if shown >= 60 {
				fmt.Fprintf(&sb, "\n... and %d more fields (truncated)", len(desc.Fields)-shown)
				break
			}
			fmt.Fprintf(&sb, "• `%s` — %s (%s)\n", f.Name, f.Label, f.Type)
			shown++
		}
		callLogger(userID, channelID).Info("described a Salesforce object", salesforceObjectAttr(args.ObjectName), logs.CountAttr(len(desc.Fields)))
		return sb.String(), true

	default:
		return "", false
	}
}
