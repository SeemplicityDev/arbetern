package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/justmike1/arbetern/sessions"
)

// toolWait covers the longest tool call the gateway serves, with a person's confirmation before it.
const toolWait = 30 * time.Minute

// CallTool calls one of the session's tools through the gateway, as the model would, and returns its text and whether it failed.
func CallTool(ctx context.Context, gatewayURL, token, name string, args json.RawMessage) (string, bool, error) {
	if trimmed := bytes.TrimSpace(args); len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return "", false, errors.New("the arguments must be one JSON object")
	}
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}
	var resp struct {
		Result *struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := newGateway(gatewayURL, token, toolWait).post(ctx, sessions.PathMCP, toolWait, req, &resp); err != nil {
		return "", false, err
	}
	switch {
	case resp.Error != nil:
		return "", false, errors.New(resp.Error.Message)
	case resp.Result == nil:
		return "", false, errors.New("the gateway answered without a result")
	}
	var text []byte
	for _, c := range resp.Result.Content {
		text = append(text, c.Text...)
	}
	return string(text), resp.Result.IsError, nil
}
