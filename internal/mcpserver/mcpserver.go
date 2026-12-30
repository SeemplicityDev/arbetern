// Package mcpserver answers the requests of a Model Context Protocol server that offers tools and nothing else.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
)

const (
	protocolVersion = "2025-11-25"

	parseError     = -32700
	invalidRequest = -32600
	methodNotFound = -32601
	invalidParams  = -32602

	maxBatch = 32
)

var (
	protocols = map[string]bool{"2025-11-25": true, "2025-06-18": true, "2025-03-26": true}
	nullID    = json.RawMessage("null")
)

// Tool is a tool as the server lists it.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"inputSchema"`
}

// Call is one call of a tool; Meta is what the client says about it beside the arguments.
type Call struct {
	Name string
	Args json.RawMessage
	Meta map[string]json.RawMessage
}

// Server offers Tools and answers their calls with Call.
type Server struct {
	Instructions string
	Tools        func() []Tool
	Call         func(ctx context.Context, c Call) (text string, failed bool)
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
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

func failure(id json.RawMessage, code int, msg string) *response {
	return &response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func encode(v any) []byte {
	body, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"Internal error"}}`)
	}
	return body
}

// Respond answers the body of one POST request.
func (s Server) Respond(ctx context.Context, w http.ResponseWriter, body []byte) {
	status, answer := s.serve(ctx, body)
	if status == http.StatusAccepted {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(answer)
}

// serve answers 202 with no body when the request held only notifications or responses.
func (s Server) serve(ctx context.Context, body []byte) (int, []byte) {
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(body, &batch); err != nil {
			return http.StatusOK, encode(failure(nullID, parseError, "Parse error"))
		}
		if len(batch) == 0 || len(batch) > maxBatch {
			return http.StatusOK, encode(failure(nullID, invalidRequest, "Invalid Request"))
		}
		var out []*response
		for _, msg := range batch {
			if resp := s.handle(ctx, msg); resp != nil {
				out = append(out, resp)
			}
		}
		if len(out) == 0 {
			return http.StatusAccepted, nil
		}
		return http.StatusOK, encode(out)
	}
	if !json.Valid(body) {
		return http.StatusOK, encode(failure(nullID, parseError, "Parse error"))
	}
	resp := s.handle(ctx, body)
	if resp == nil {
		return http.StatusAccepted, nil
	}
	return http.StatusOK, encode(resp)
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

func (s Server) handle(ctx context.Context, raw json.RawMessage) *response {
	var m struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  *string         `json:"method"`
		Params  json.RawMessage `json:"params"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return failure(nullID, invalidRequest, "Invalid Request")
	}
	id := nullID
	if m.ID != nil && validID(m.ID) {
		id = m.ID
	}
	if m.Method == nil {
		if m.Result != nil || m.Error != nil {
			return nil
		}
		return failure(id, invalidRequest, "Invalid Request")
	}
	if m.ID == nil {
		return nil
	}
	if m.JSONRPC != "2.0" || !validID(m.ID) {
		return failure(id, invalidRequest, "Invalid Request")
	}
	result, rerr := s.dispatch(ctx, *m.Method, m.Params)
	if rerr != nil {
		return &response{JSONRPC: "2.0", ID: id, Error: rerr}
	}
	return &response{JSONRPC: "2.0", ID: id, Result: result}
}

func (s Server) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(params) > 0 && json.Unmarshal(params, &p) != nil {
			return nil, &rpcError{Code: invalidParams, Message: "Invalid params"}
		}
		version := protocolVersion
		if protocols[p.ProtocolVersion] {
			version = p.ProtocolVersion
		}
		result := map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "arbetern", "version": "1"},
		}
		if s.Instructions != "" {
			result["instructions"] = s.Instructions
		}
		return result, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := s.Tools()
		if tools == nil {
			tools = []Tool{}
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Meta      json.RawMessage `json:"_meta"`
		}
		if json.Unmarshal(params, &p) != nil || p.Name == "" {
			return nil, &rpcError{Code: invalidParams, Message: "Invalid params: tools/call needs a tool name"}
		}
		args := bytes.TrimSpace(p.Arguments)
		if len(args) == 0 || bytes.Equal(args, nullID) {
			args = []byte("{}")
		}
		if args[0] != '{' {
			return nil, &rpcError{Code: invalidParams, Message: "Invalid params: arguments must be an object"}
		}
		call := Call{Name: p.Name, Args: args}
		_ = json.Unmarshal(p.Meta, &call.Meta)
		text, failed := s.Call(ctx, call)
		return toolResult{Content: []toolText{{Type: "text", Text: text}}, IsError: failed}, nil
	}
	return nil, &rpcError{Code: methodNotFound, Message: "Method not found"}
}
