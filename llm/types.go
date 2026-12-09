// Package llm holds the tool schema type, the model labels a deployment may name, the providers that serve them and the embedder; chat itself runs in sessions.
package llm

import "encoding/json"

// Tool describes one function a model may call; every integration contributes its tools as this type.
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// ToolFunction is the function metadata inside a Tool.
type ToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}
