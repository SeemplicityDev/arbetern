package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/nvd"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) nvdTools() []llm.Tool {
	var tools []llm.Tool
	if h.nvdClient != nil {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolLookupCVE,
				Description: "Look up a specific CVE by its ID from the NVD (National Vulnerability Database). Returns full details: description, CVSS scores, affected products (CPEs), weaknesses (CWEs), and references. ALWAYS call this tool FIRST when the user mentions a CVE ID (e.g. CVE-2025-13836) to get authoritative data before searching code.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"cve_id":{"type":"string","description":"The CVE identifier (e.g. 'CVE-2025-13836')"}
					},
					"required":["cve_id"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolSearchCVE,
				Description: "Search NVD for CVEs by keyword. Returns matching CVEs with their descriptions and CVSS scores. Useful for finding CVEs related to a specific library, product, or vulnerability type when you don't have the exact CVE ID.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"keyword":{"type":"string","description":"Search keyword(s) to match against CVE descriptions (e.g. 'log4j remote code execution', 'jackson-databind')"},
						"results_per_page":{"type":"integer","description":"Number of results to return (default: 5, max: 20)"}
					},
					"required":["keyword"]
				}`),
			},
		})
	}
	return tools
}

func (h *GeneralHandler) executeNVDTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolLookupCVE:
		if h.nvdClient == nil {
			return "Error: NVD integration is not configured.", true
		}
		args, errMsg := parseToolArgs[struct {
			CVEID string `json:"cve_id"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		args.CVEID = strings.TrimSpace(strings.ToUpper(args.CVEID))
		if args.CVEID == "" {
			return "Error: cve_id is required.", true
		}
		cve, err := h.nvdClient.LookupCVE(ctx, args.CVEID)
		if err != nil {
			return fmt.Sprintf("Error looking up %s: %v", args.CVEID, err), true
		}
		callLogger(userID, channelID).Info("looked up a CVE", cveAttr(args.CVEID))
		return nvd.FormatCVE(cve), true

	case ToolSearchCVE:
		if h.nvdClient == nil {
			return "Error: NVD integration is not configured.", true
		}
		args, errMsg := parseToolArgs[struct {
			Keyword        string `json:"keyword"`
			ResultsPerPage int    `json:"results_per_page"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.Keyword == "" {
			return "Error: keyword is required.", true
		}
		items, total, err := h.nvdClient.SearchCVE(ctx, args.Keyword, args.ResultsPerPage)
		if err != nil {
			return fmt.Sprintf("Error searching NVD: %v", err), true
		}
		if len(items) == 0 {
			return fmt.Sprintf("No CVEs found matching '%s'.", args.Keyword), true
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Found %d CVEs matching '%s' (showing %d):\n\n", total, args.Keyword, len(items))
		for _, item := range items {
			sb.WriteString(nvd.FormatCVE(&item))
			sb.WriteString("\n---\n")
		}
		callLogger(userID, channelID).Info("searched the NVD", logs.QueryAttr(args.Keyword), logs.CountAttr(total))
		return sb.String(), true

	default:
		return "", false
	}
}
