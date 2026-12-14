package sessions

import (
	"context"
	"encoding/json"
	"time"

	"github.com/justmike1/arbetern/access"
)

// ToolSpec describes one integration tool the gateway may serve.
type ToolSpec struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Integration string
	Write       bool
	Confirm     bool
	Timeout     time.Duration
	// Sensitive tools return data that is kept in memory only and never stored.
	Sensitive bool
}

// ToolCall is one call a session makes on behalf of its speaker.
type ToolCall struct {
	Session *Session
	Speaker access.Principal
	Name    string
	Args    json.RawMessage
	State   StateStore
	// Sensitive keeps what the call caches for later calls out of State, in memory.
	Sensitive bool
}

// Toolbox is the integration tool catalogue behind the gateway.
type Toolbox interface {
	Tools() []ToolSpec
	Call(ctx context.Context, call ToolCall) (text string, failed bool)
}

// Requirer is a Toolbox whose calls can touch more than their own integration; the gateway authorises every request it returns.
type Requirer interface {
	Requires(name string, args json.RawMessage) []access.Request
}

// Resourcer is a Toolbox that knows which channel, repository or item a call reaches when its argument names do not say.
type Resourcer interface {
	Resources(name string, args json.RawMessage) (resources map[string]string, ok bool)
}

// ItemResource is the resource under which a call names the item of source it changes.
func ItemResource(source string) string { return "item:" + source }

// ArgRecorder is a Toolbox that knows which arguments of a call carry content a record of the call must not keep.
type ArgRecorder interface {
	RecordArgs(name string, args json.RawMessage) string
}

// StateStore keeps values that later tool calls of the same session need.
type StateStore interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Put(ctx context.Context, key string, value []byte)
}

// Authorizer decides every call a session makes; *access.Engine is one.
type Authorizer interface {
	Authorize(ctx context.Context, p access.Principal, r access.Request) access.Decision
}

// Auditor records what sessions did; *access.Audit is one.
type Auditor interface {
	Record(e access.Entry)
}
