package commands

import (
	"context"
	"encoding/json"

	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) httpTools() []llm.Tool {
	return []llm.Tool{{
		Type: "function",
		Function: llm.ToolFunction{
			Name:        ToolHTTPGet,
			Description: "Perform a read-only HTTP GET against a public URL and return the response body (truncated). Intended for fetching public metadata such as GitHub releases JSON (e.g. https://api.github.com/repos/<owner>/<repo>/releases/latest), raw files on GitHub (e.g. https://raw.githubusercontent.com/<owner>/<repo>/<branch>/<path>), or other small public JSON / YAML / text endpoints. Only http(s) schemes are allowed; the request must NOT carry credentials. For Helm chart version checks, fetch the chart's upstream `Chart.yaml` directly from its source repo on GitHub (raw.githubusercontent.com) instead of trying to scrape a Helm index or an OCI registry. Do NOT use to circumvent existing tools (use get_file_content, github_*, datadog_*, etc. when applicable).",
			Parameters: json.RawMessage(`{
				"type":"object",
				"properties":{
					"url":{"type":"string","description":"Full https:// (or http://) URL to GET. No auth headers, no body, no redirects to private hosts."},
					"accept":{"type":"string","description":"Optional Accept header. Defaults to 'application/json, application/yaml, text/yaml, text/plain, */*'."},
					"max_bytes":{"type":"integer","description":"Cap on the response body returned to the model (1..1048576). Defaults to 200000. Larger responses are truncated with a marker."}
				},
				"required":["url"]
			}`),
		},
	}}
}

func (h *GeneralHandler) executeHTTPTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolHTTPGet:
		args, errMsg := parseToolArgs[struct {
			URL      string `json:"url"`
			Accept   string `json:"accept"`
			MaxBytes int    `json:"max_bytes"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		return doHTTPGet(ctx, args.URL, args.Accept, args.MaxBytes, userID, channelID), true

	default:
		return "", false
	}
}
