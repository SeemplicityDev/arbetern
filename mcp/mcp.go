// Package mcp registers Model Context Protocol servers as connectors, stores
// them under Prefix in the state bucket, discovers their tools and calls them.
// Who may use a connector is decided by the access policy, not here.
package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/store"
)

// Prefix is the object prefix connectors are stored under.
const Prefix = "mcp/"

const (
	TransportHTTP = "http"

	// MaskedValue replaces literal header values in API responses; sending it
	// back on update keeps the stored value.
	MaskedValue = "••••••••"

	discoveryTimeout = 30 * time.Second
	callTimeout      = 90 * time.Second
	maxLLMToolName   = 64
)

var (
	ErrNotFound  = errors.New("connector not found")
	ErrDisabled  = errors.New("connector is disabled")
	ErrForbidden = errors.New("changing connectors is restricted to the configured admin group")
	ErrChanged   = errors.New("the connector's URL changed while it was being tested; test it again")
)

// IntegrationPrefix starts the access-policy integration id of a connector: mcp:<connector id>.
const IntegrationPrefix = "mcp:"

// ToolInfo is a tool advertised by an MCP server; ReadOnly is the server's own readOnlyHint.
type ToolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	ReadOnly    bool            `json:"read_only,omitempty"`
}

// Connector is one registered MCP server.
type Connector struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Transport   string            `json:"transport"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers,omitempty"`
	OAuth       *OAuth            `json:"oauth,omitempty"`
	Enabled     bool              `json:"enabled"`
	// Sensitive keeps the connector's results in memory only; see docs/SENSITIVE.md.
	Sensitive       bool       `json:"sensitive,omitempty"`
	Tools           []ToolInfo `json:"tools,omitempty"`
	ServerName      string     `json:"server_name,omitempty"`
	ServerVersion   string     `json:"server_version,omitempty"`
	ProtocolVersion string     `json:"protocol_version,omitempty"`
	LastCheck       string     `json:"last_check,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	CreatedBy       string     `json:"created_by,omitempty"`
	CreatedAt       string     `json:"created_at"`
	UpdatedAt       string     `json:"updated_at,omitempty"`
	// ClearedHeaders names the stored headers an update dropped because the URL moved to another server; only that update's result carries it.
	ClearedHeaders []string `json:"cleared_headers,omitempty"`
}

// Patch carries the fields a PATCH request may change; nil means unchanged.
type Patch struct {
	Name        *string            `json:"name"`
	Description *string            `json:"description"`
	URL         *string            `json:"url"`
	Headers     *map[string]string `json:"headers"`
	OAuth       *OAuth             `json:"oauth"`
	Enabled     *bool              `json:"enabled"`
	Sensitive   *bool              `json:"sensitive"`
}

// ConnectorTool is one connector tool as a session is offered it.
type ConnectorTool struct {
	ConnectorID   string
	ConnectorName string
	Tool          ToolInfo
	LLMName       string
}

// Description prefixes the tool description with its connector so the model
// can tell MCP tools apart from built-in ones.
func (t ConnectorTool) Description() string {
	d := strings.TrimSpace(t.Tool.Description)
	if d == "" {
		d = "MCP tool " + t.Tool.Name
	}
	return fmt.Sprintf("[MCP: %s] %s", t.ConnectorName, d)
}

// Schema returns the tool's input schema, defaulting to an empty object.
func (t ConnectorTool) Schema() json.RawMessage {
	s := t.Tool.InputSchema
	if len(s) == 0 || string(s) == "null" {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return s
}

// Registry serves connectors from the state bucket.
type Registry struct {
	docs   *store.Documents[Connector]
	http   *http.Client
	tokens *tokenCache

	mu        sync.RWMutex
	authorize func(*http.Request) bool
}

// New loads the connectors stored under Prefix.
func New(ctx context.Context, b *store.Backend) (*Registry, error) {
	r := &Registry{
		http:   httpx.SafeClient(callTimeout, 3),
		tokens: newTokenCache(),
		docs: store.NewDocuments(b, Prefix, store.FlatKeyRe, func(c *Connector) error {
			if c.ID == "" || !store.IDRe.MatchString(c.ID) {
				return errors.New("missing or invalid id")
			}
			return nil
		}),
	}
	if err := r.docs.Load(ctx); err != nil {
		return nil, fmt.Errorf("load mcp connectors: %w", err)
	}
	return r, nil
}

// StartRefresh picks up connectors written by other replicas every interval.
func (r *Registry) StartRefresh(ctx context.Context, interval time.Duration) {
	r.docs.StartRefresh(ctx, interval, nil)
}

// CatchUp takes over what other replicas stored before the call.
func (r *Registry) CatchUp(ctx context.Context) error { return r.docs.CatchUp(ctx) }

// Count is the number of registered connectors.
func (r *Registry) Count() int { return r.docs.Len() }

func docKey(id string) string { return id + ".json" }

func normalize(c *Connector) {
	if c.Transport == "" {
		c.Transport = TransportHTTP
	}
}

// SetAuthorizer installs the check every request that adds, changes, tests
// or deletes a connector must pass. Reads stay open to every console user.
func (r *Registry) SetAuthorizer(fn func(*http.Request) bool) {
	r.mu.Lock()
	r.authorize = fn
	r.mu.Unlock()
}

func (r *Registry) authorized(req *http.Request) bool {
	r.mu.RLock()
	fn := r.authorize
	r.mu.RUnlock()
	return fn == nil || fn(req)
}

// List returns every connector with header values masked, sorted by name.
func (r *Registry) List() []Connector {
	out := make([]Connector, 0, r.docs.Len())
	r.docs.Range(func(_ string, c *Connector) {
		normalize(c)
		out = append(out, c.public())
	})
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// Get returns a connector with header values masked.
func (r *Registry) Get(id string) (*Connector, bool) {
	c, ok := r.docs.Get(docKey(id))
	if !ok {
		return nil, false
	}
	normalize(c)
	p := c.public()
	return &p, true
}

// Sensitive reports whether integration is a connector marked sensitive.
func (r *Registry) Sensitive(integration string) bool {
	id, ok := strings.CutPrefix(integration, IntegrationPrefix)
	if !ok {
		return false
	}
	c, ok := r.docs.Get(docKey(id))
	return ok && c.Sensitive
}

// Create validates and stores a new connector from the name, description, URL, headers and enabled flag of in.
func (r *Registry) Create(ctx context.Context, in Connector) (*Connector, error) {
	c := Connector{
		Name:        strings.TrimSpace(in.Name),
		Description: strings.TrimSpace(in.Description),
		Transport:   TransportHTTP,
		URL:         strings.TrimSpace(in.URL),
		Headers:     cleanHeaders(in.Headers, nil),
		OAuth:       cleanOAuth(in.OAuth, nil),
		Enabled:     in.Enabled,
		Sensitive:   in.Sensitive,
		CreatedBy:   strings.TrimSpace(in.CreatedBy),
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	if err := validate(&c); err != nil {
		return nil, err
	}
	id, err := store.NewID()
	if err != nil {
		return nil, err
	}
	c.ID = id
	if err := r.docs.Create(ctx, docKey(id), &c); err != nil {
		return nil, err
	}
	p := c.public()
	return &p, nil
}

// Update applies a partial change. A changed URL or headers clears the
// discovered tools until the connector is tested again, and a URL on another
// scheme, host or port keeps only the header values the same update carries.
func (r *Registry) Update(ctx context.Context, id string, p Patch) (*Connector, error) {
	var cleared []string
	c, err := r.docs.Update(ctx, docKey(id), func(c *Connector) error {
		normalize(c)
		cleared = nil
		if p.Name != nil {
			c.Name = strings.TrimSpace(*p.Name)
		}
		if p.Description != nil {
			c.Description = strings.TrimSpace(*p.Description)
		}
		endpointChanged := false
		stored, storedOAuth, nextOAuth := c.Headers, c.OAuth, p.OAuth
		if p.URL != nil && strings.TrimSpace(*p.URL) != c.URL {
			if serverOf(*p.URL) != serverOf(c.URL) {
				// A masked value stands for a stored secret; it must not follow the connector to another server.
				stored, storedOAuth = nil, nil
				cleared = droppedByMove(c.Headers, p.Headers)
				c.Headers = nil
				if nextOAuth == nil && c.OAuth != nil {
					kept := *c.OAuth
					kept.ClientSecret = MaskedValue
					nextOAuth = &kept
				}
			}
			c.URL = strings.TrimSpace(*p.URL)
			endpointChanged = true
		}
		if p.Headers != nil {
			c.Headers = cleanHeaders(*p.Headers, stored)
			endpointChanged = true
		}
		if nextOAuth != nil {
			if storedOAuth != nil && serverOf(nextOAuth.TokenURL) != serverOf(storedOAuth.TokenURL) {
				storedOAuth = nil
			}
			c.OAuth = cleanOAuth(nextOAuth, storedOAuth)
			endpointChanged = true
		}
		if p.Enabled != nil {
			c.Enabled = *p.Enabled
		}
		if p.Sensitive != nil {
			c.Sensitive = *p.Sensitive
		}
		if endpointChanged {
			c.Tools = nil
			c.ServerName, c.ServerVersion, c.ProtocolVersion = "", "", ""
			c.LastCheck, c.LastError = "", ""
		}
		if err := validate(c); err != nil {
			return err
		}
		c.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	pub := c.public()
	pub.ClearedHeaders = cleared
	return &pub, nil
}

func (r *Registry) find(ctx context.Context, id string) (*Connector, error) {
	c, err := r.docs.Find(ctx, docKey(id))
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("read connector %s: %w", id, err)
	}
	return c, nil
}

// Delete removes a connector.
func (r *Registry) Delete(ctx context.Context, id string) error {
	if _, err := r.find(ctx, id); err != nil {
		return err
	}
	if err := r.docs.Delete(ctx, docKey(id)); err != nil {
		return fmt.Errorf("delete connector: %w", err)
	}
	return nil
}

// Test performs the MCP handshake and tool discovery, recording the outcome
// on the connector. A failed probe is stored as LastError, not returned.
func (r *Registry) Test(ctx context.Context, id string) (*Connector, error) {
	snapshot, err := r.find(ctx, id)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	client := r.client(snapshot)
	info, err := client.Initialize(ctx)
	var tools []ToolInfo
	if err == nil {
		tools, err = client.ListTools(ctx)
	}

	c, uerr := r.docs.Update(ctx, docKey(id), func(c *Connector) error {
		normalize(c)
		// The tools and their read-only marks must describe the server the connector points at now.
		if c.URL != snapshot.URL {
			return ErrChanged
		}
		c.LastCheck = time.Now().UTC().Format(time.RFC3339)
		if err != nil {
			c.LastError = err.Error()
			return nil
		}
		c.LastError = ""
		c.Tools = tools
		c.ServerName, c.ServerVersion, c.ProtocolVersion = info.Name, info.Version, info.ProtocolVersion
		return nil
	})
	if errors.Is(uerr, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if uerr != nil {
		return nil, uerr
	}
	p := c.public()
	return &p, nil
}

// Tools returns the tools of every enabled, healthy connector, each with a unique LLM-safe name.
func (r *Registry) Tools() []ConnectorTool {
	var eligible []*Connector
	r.docs.Range(func(_ string, c *Connector) {
		if c.Enabled && c.LastError == "" && len(c.Tools) > 0 {
			eligible = append(eligible, c)
		}
	})
	sort.Slice(eligible, func(i, j int) bool { return eligible[i].ID < eligible[j].ID })
	type candidate struct {
		c    *Connector
		t    ToolInfo
		base string
	}
	var all []candidate
	shared := map[string]int{}
	for _, c := range eligible {
		prefix := "mcp_" + store.Slugify(c.Name, "server")
		for _, t := range c.Tools {
			base := llmToolBase(prefix, t.Name)
			all = append(all, candidate{c, t, base})
			shared[base]++
		}
	}
	// A shared name gets a suffix of its connector and tool, not of its position, so a reordered tool list never maps a name to another tool.
	var out []ConnectorTool
	taken := map[string]bool{}
	for _, cd := range all {
		name := cd.base
		if shared[cd.base] > 1 {
			sum := sha256.Sum256([]byte(cd.c.ID + "/" + cd.t.Name))
			name = withNameSuffix(cd.base, "_"+hex.EncodeToString(sum[:3]))
		}
		for i := 2; taken[name]; i++ {
			name = withNameSuffix(cd.base, fmt.Sprintf("_%d", i))
		}
		taken[name] = true
		out = append(out, ConnectorTool{ConnectorID: cd.c.ID, ConnectorName: cd.c.Name, Tool: cd.t, LLMName: name})
	}
	return out
}

// Call invokes a tool on a connector and returns its text output. A tool-side
// error is returned as text prefixed with "Error" so the model can react.
func (r *Registry) Call(ctx context.Context, connectorID, tool string, args json.RawMessage) (string, error) {
	c, ok := r.docs.Get(docKey(connectorID))
	if !ok {
		return "", ErrNotFound
	}
	if !c.Enabled {
		return "", ErrDisabled
	}
	snapshot := *c

	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	client := r.client(&snapshot)
	if _, err := client.Initialize(ctx); err != nil {
		return "", err
	}
	text, isError, err := client.CallTool(ctx, tool, args)
	if err != nil {
		return "", err
	}
	if isError {
		return "Error from " + snapshot.Name + ": " + text, nil
	}
	if text == "" {
		return "(no output)", nil
	}
	return text, nil
}

func (r *Registry) client(c *Connector) *Client {
	out := &Client{url: c.URL, headers: c.Headers, http: r.http}
	if c.OAuth != nil {
		creds := *c.OAuth
		out.bearer = func(ctx context.Context) (string, error) { return r.tokens.get(ctx, creds) }
		out.rejected = func(token string) { r.tokens.drop(creds, token) }
	}
	return out
}

func (c Connector) public() Connector {
	out := c
	out.ClearedHeaders = nil
	if c.OAuth != nil {
		o := *c.OAuth
		if !envRefRe.MatchString(o.ClientSecret) {
			o.ClientSecret = MaskedValue
		}
		out.OAuth = &o
	}
	if len(c.Headers) > 0 {
		out.Headers = make(map[string]string, len(c.Headers))
		for k, v := range c.Headers {
			if envRefRe.MatchString(v) {
				out.Headers[k] = v
			} else {
				out.Headers[k] = MaskedValue
			}
		}
	}
	return out
}

func serverOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	return scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

func droppedByMove(stored map[string]string, sent *map[string]string) []string {
	var names []string
	if sent == nil {
		for k := range stored {
			names = append(names, k)
		}
	} else {
		for k, v := range *sent {
			k = strings.TrimSpace(k)
			if _, ok := stored[k]; ok && strings.TrimSpace(v) == MaskedValue {
				names = append(names, k)
			}
		}
	}
	sort.Strings(names)
	return slices.Compact(names)
}

var headerNameRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// cleanHeaders drops empty entries and keeps the previously stored value for
// any header sent back masked.
func cleanHeaders(in, previous map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		if v == MaskedValue {
			if prev, ok := previous[k]; ok {
				out[k] = prev
			}
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validate(c *Connector) error {
	switch {
	case c.Name == "":
		return errors.New("name is required")
	case len(c.Name) > 80:
		return errors.New("name must be at most 80 characters")
	case len(c.Description) > 240:
		return errors.New("description must be at most 240 characters")
	case c.URL == "":
		return errors.New("url is required")
	}
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("url must be an absolute http(s) URL")
	}
	if err := httpx.ValidateURL(c.URL); err != nil {
		return err
	}
	if c.OAuth != nil {
		if err := validateOAuth(c.OAuth, c.Headers); err != nil {
			return err
		}
	}
	for k, v := range c.Headers {
		if !headerNameRe.MatchString(k) {
			return fmt.Errorf("invalid header name %q", k)
		}
		for _, ref := range EnvRefs(v) {
			if !EnvAllowed(ref) {
				return fmt.Errorf("header %q references ${%s}, which connectors may not read; "+
					"only MCP_* variables and those listed in MCP_ALLOWED_ENV are available", k, ref)
			}
		}
	}
	return nil
}

var toolNameRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func llmToolBase(prefix, tool string) string {
	base := prefix + "_" + strings.Trim(toolNameRe.ReplaceAllString(tool, "_"), "_")
	if len(base) > maxLLMToolName {
		base = base[:maxLLMToolName]
	}
	return base
}

func withNameSuffix(base, suffix string) string {
	return base[:min(len(base), maxLLMToolName-len(suffix))] + suffix
}

type createRequest struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	OAuth       *OAuth            `json:"oauth"`
	Enabled     bool              `json:"enabled"`
	Sensitive   bool              `json:"sensitive"`
}

// RegisterRoutes mounts the connector API:
//
//	GET    /api/mcp             → list connectors (header values masked)
//	POST   /api/mcp             → create a connector
//	GET    /api/mcp/{id}        → one connector
//	PATCH  /api/mcp/{id}        → partial update; cleared_headers lists what a move to another server dropped
//	DELETE /api/mcp/{id}        → delete
//	POST   /api/mcp/{id}/test   → handshake + tool discovery, result stored
//
// Every verb but GET is subject to the authorizer installed with
// SetAuthorizer. userFor resolves the requesting user for created_by; may be nil.
func (r *Registry) RegisterRoutes(apiMux httpx.Router, userFor func(*http.Request) string) {
	apiMux.HandleFunc("/api/mcp", func(w http.ResponseWriter, req *http.Request) {
		if err := httpx.CheckSameOrigin(req); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		switch req.Method {
		case http.MethodGet:
			httpx.WriteJSON(w, http.StatusOK, r.List())
		case http.MethodPost:
			if !r.authorized(req) {
				http.Error(w, ErrForbidden.Error(), http.StatusForbidden)
				return
			}
			var in createRequest
			if err := decodeBody(req, &in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			draft := Connector{Name: in.Name, Description: in.Description, URL: in.URL, Headers: in.Headers, OAuth: in.OAuth, Enabled: in.Enabled, Sensitive: in.Sensitive}
			if userFor != nil {
				draft.CreatedBy = userFor(req)
			}
			c, err := r.Create(req.Context(), draft)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			httpx.WriteJSON(w, http.StatusCreated, c)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	apiMux.HandleFunc("/api/mcp/{id}", func(w http.ResponseWriter, req *http.Request) {
		if err := httpx.CheckSameOrigin(req); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		id := req.PathValue("id")
		if req.Method != http.MethodGet && !r.authorized(req) {
			http.Error(w, ErrForbidden.Error(), http.StatusForbidden)
			return
		}
		switch req.Method {
		case http.MethodGet:
			c, ok := r.Get(id)
			if !ok {
				http.Error(w, ErrNotFound.Error(), http.StatusNotFound)
				return
			}
			httpx.WriteJSON(w, http.StatusOK, c)
		case http.MethodPatch, http.MethodPut:
			var p Patch
			if err := decodeBody(req, &p); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			c, err := r.Update(req.Context(), id, p)
			if err != nil {
				http.Error(w, err.Error(), statusFor(err))
				return
			}
			httpx.WriteJSON(w, http.StatusOK, c)
		case http.MethodDelete:
			if err := r.Delete(req.Context(), id); err != nil {
				http.Error(w, err.Error(), statusFor(err))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	apiMux.HandleFunc("/api/mcp/{id}/test", func(w http.ResponseWriter, req *http.Request) {
		if err := httpx.CheckSameOrigin(req); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if req.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !r.authorized(req) {
			http.Error(w, ErrForbidden.Error(), http.StatusForbidden)
			return
		}
		c, err := r.Test(req.Context(), req.PathValue("id"))
		if err != nil {
			http.Error(w, err.Error(), statusFor(err))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, c)
	})
}

func statusFor(err error) int {
	switch {
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrChanged):
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

func decodeBody(req *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(req.Body, 256<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}
