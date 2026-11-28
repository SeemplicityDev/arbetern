package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/justmike1/arbetern/sessions"
)

const (
	mcpProtocolVersion = "2025-11-25"

	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602

	maxBatch = 32
)

var (
	mcpProtocols = map[string]bool{"2025-11-25": true, "2025-06-18": true, "2025-03-26": true}
	nullID       = json.RawMessage("null")
	emptySchema  = json.RawMessage(`{"type":"object","properties":{}}`)
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type toolText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []toolText `json:"content"`
	IsError bool       `json:"isError"`
}

type rpcServer struct {
	instructions string
	tools        func() []sessions.Tool
	call         func(ctx context.Context, name string, args json.RawMessage) (text string, failed bool)
}

func rpcFailure(id json.RawMessage, code int, msg string) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func encodeRPC(v any) []byte {
	body, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"Internal error"}}`)
	}
	return body
}

// serve answers one MCP POST body; 202 with no body means it held only notifications or responses.
func (s rpcServer) serve(ctx context.Context, body []byte) (int, []byte) {
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(body, &batch); err != nil {
			return http.StatusOK, encodeRPC(rpcFailure(nullID, rpcParseError, "Parse error"))
		}
		if len(batch) == 0 || len(batch) > maxBatch {
			return http.StatusOK, encodeRPC(rpcFailure(nullID, rpcInvalidRequest, "Invalid Request"))
		}
		var out []*rpcResponse
		for _, msg := range batch {
			if resp := s.handle(ctx, msg); resp != nil {
				out = append(out, resp)
			}
		}
		if len(out) == 0 {
			return http.StatusAccepted, nil
		}
		return http.StatusOK, encodeRPC(out)
	}
	if !json.Valid(body) {
		return http.StatusOK, encodeRPC(rpcFailure(nullID, rpcParseError, "Parse error"))
	}
	resp := s.handle(ctx, body)
	if resp == nil {
		return http.StatusAccepted, nil
	}
	return http.StatusOK, encodeRPC(resp)
}

func validID(id json.RawMessage) bool {
	var v any
	if json.Unmarshal(id, &v) != nil {
		return false
	}
	switch v.(type) {
	case string, float64:
		return true
	}
	return false
}

func (s rpcServer) handle(ctx context.Context, raw json.RawMessage) *rpcResponse {
	var m struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  *string         `json:"method"`
		Params  json.RawMessage `json:"params"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return rpcFailure(nullID, rpcInvalidRequest, "Invalid Request")
	}
	id := nullID
	if m.ID != nil && validID(m.ID) {
		id = m.ID
	}
	if m.Method == nil {
		if m.Result != nil || m.Error != nil {
			return nil
		}
		return rpcFailure(id, rpcInvalidRequest, "Invalid Request")
	}
	if m.ID == nil {
		return nil
	}
	if m.JSONRPC != "2.0" || !validID(m.ID) {
		return rpcFailure(id, rpcInvalidRequest, "Invalid Request")
	}
	result, rerr := s.dispatch(ctx, *m.Method, m.Params)
	if rerr != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: id, Error: rerr}
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func (s rpcServer) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(params) > 0 && json.Unmarshal(params, &p) != nil {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "Invalid params"}
		}
		version := mcpProtocolVersion
		if mcpProtocols[p.ProtocolVersion] {
			version = p.ProtocolVersion
		}
		result := map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "arbetern", "version": "1"},
		}
		if s.instructions != "" {
			result["instructions"] = s.instructions
		}
		return result, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := s.tools()
		if tools == nil {
			tools = []sessions.Tool{}
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(params, &p) != nil || p.Name == "" {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "Invalid params: tools/call needs a tool name"}
		}
		args := bytes.TrimSpace(p.Arguments)
		if len(args) == 0 || bytes.Equal(args, nullID) {
			args = []byte("{}")
		}
		if args[0] != '{' {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "Invalid params: arguments must be an object"}
		}
		text, failed := s.call(ctx, p.Name, args)
		return toolResult{Content: []toolText{{Type: "text", Text: text}}, IsError: failed}, nil
	}
	return nil, &rpcError{Code: rpcMethodNotFound, Message: "Method not found"}
}
