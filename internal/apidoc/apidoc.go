// Package apidoc builds the console API's OpenAPI 3.1 document from a catalog of operations, checked against the
// routes the API mux actually registered.
package apidoc

import (
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Mux serves through an http.ServeMux and remembers every pattern registered on it.
type Mux struct {
	mux      *http.ServeMux
	mu       sync.Mutex
	patterns []string
}

func NewMux() *Mux { return &Mux{mux: http.NewServeMux()} }

func (m *Mux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.mu.Lock()
	m.patterns = append(m.patterns, pattern)
	m.mu.Unlock()
	m.mux.HandleFunc(pattern, handler)
}

func (m *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) { m.mux.ServeHTTP(w, r) }

// Patterns are the registered patterns in registration order.
func (m *Mux) Patterns() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.patterns)
}

// Op is one operation of the API.
type Op struct {
	Method  string
	Path    string
	Tag     string
	Summary string
	Notes   string
	// Role is the console role the operation takes; empty when any signed-in person may call it.
	Role string
	// Key is what an API key needs to call the operation; empty when none may.
	Key    string
	Query  []Param
	Body   any
	Answer any
	// Status is the success status when it is not 200.
	Status int
}

// Param is a query parameter; path parameters come from the {name} segments of Op.Path.
type Param struct {
	Name     string
	Doc      string
	Type     string
	Required bool
}

// Tag groups operations; the document lists tags in the order given.
type Tag struct {
	Name string
	Doc  string
}

// Info is what the document says about the API as a whole.
type Info struct {
	Title   string
	Version string
	Doc     string
	Tags    []Tag
	// Cookie names the session cookie the auth proxy sets, which authenticates calls from outside the browser.
	Cookie string
}

const (
	securityScheme = "sessionCookie"
	keyScheme      = "apiKey"
)

var pathParam = regexp.MustCompile(`\{([^}]+)\}`)

// Document is the OpenAPI document of ops, plus every registered pattern no op covers, marked x-undocumented.
func Document(info Info, ops []Op, patterns []string) map[string]any {
	schemas := newSchemaSet()
	paths := map[string]map[string]any{}
	add := func(method, path string, op map[string]any) {
		if paths[path] == nil {
			paths[path] = map[string]any{}
		}
		paths[path][strings.ToLower(method)] = op
	}
	for _, op := range ops {
		add(op.Method, op.Path, operation(op, schemas))
	}
	for _, p := range Uncovered(ops, patterns) {
		method, path := splitPattern(p)
		if method == "" {
			method = http.MethodGet
		}
		add(method, path, map[string]any{
			"tags":           []string{"Undocumented"},
			"summary":        "Registered route without an entry in the API catalog",
			"operationId":    operationID(method, path),
			"parameters":     pathParams(path),
			"responses":      map[string]any{"default": map[string]any{"description": "Not described."}},
			"x-undocumented": true,
			"x-pattern":      p,
		})
	}
	tags := make([]map[string]any, 0, len(info.Tags)+1)
	for _, t := range info.Tags {
		tags = append(tags, map[string]any{"name": t.Name, "description": t.Doc})
	}
	schemas.defs["Error"] = map[string]any{
		"type":       "object",
		"properties": map[string]any{"error": map[string]any{"type": "string"}},
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       info.Title,
			"version":     info.Version,
			"description": info.Doc,
		},
		"servers":  []map[string]any{{"url": "/"}},
		"tags":     tags,
		"security": []map[string]any{{securityScheme: []string{}}, {keyScheme: []string{}}},
		"paths":    paths,
		"components": map[string]any{
			"schemas": schemas.defs,
			"securitySchemes": map[string]any{
				securityScheme: map[string]any{
					"type": "apiKey",
					"in":   "cookie",
					"name": info.Cookie,
					"description": "The session cookie the sign-in proxy sets. In the browser it is sent with every call; " +
						"from a script, copy it from the browser's developer tools and send it as a Cookie header.",
				},
				keyScheme: map[string]any{
					"type":   "http",
					"scheme": "bearer",
					"description": "An API key, created by an access admin and sent as Authorization: Bearer <key>. " +
						"It acts as itself, not as a person, and does only what its own permissions list.",
				},
			},
		},
	}
}

func operation(op Op, schemas *schemaSet) map[string]any {
	out := map[string]any{
		"tags":        []string{op.Tag},
		"summary":     op.Summary,
		"operationId": operationID(op.Method, op.Path),
	}
	notes := op.Notes
	if op.Role != "" {
		out["x-role"] = op.Role
		notes = strings.TrimSpace("Takes the " + op.Role + " role.\n\n" + notes)
	}
	if op.Key != "" {
		out["x-key"] = op.Key
		notes = strings.TrimSpace(notes + "\n\nWith an API key: " + op.Key + ".")
	} else {
		notes = strings.TrimSpace(notes + "\n\nNot open to API keys.")
	}
	if notes != "" {
		out["description"] = notes
	}
	params := pathParams(op.Path)
	for _, q := range op.Query {
		typ := q.Type
		if typ == "" {
			typ = "string"
		}
		params = append(params, map[string]any{
			"name": q.Name, "in": "query", "required": q.Required, "description": q.Doc,
			"schema": map[string]any{"type": typ},
		})
	}
	if len(params) > 0 {
		out["parameters"] = params
	}
	if op.Body != nil {
		out["requestBody"] = map[string]any{
			"content": map[string]any{"application/json": map[string]any{"schema": schemas.of(op.Body)}},
		}
	}
	status := op.Status
	if status == 0 {
		status = http.StatusOK
	}
	ok := map[string]any{"description": http.StatusText(status)}
	if op.Answer != nil {
		ok["content"] = map[string]any{"application/json": map[string]any{"schema": schemas.of(op.Answer)}}
	}
	out["responses"] = map[string]any{
		strconv.Itoa(status): ok,
		"default": map[string]any{
			"description": "An error, as JSON {\"error\": …} or plain text.",
			"content":     map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Error"}}},
		},
	}
	return out
}

func pathParams(path string) []map[string]any {
	var out []map[string]any
	for _, m := range pathParam.FindAllStringSubmatch(path, -1) {
		out = append(out, map[string]any{"name": m[1], "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
	}
	return out
}

func operationID(method, path string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '{' || r == '}' || r == '.' || r == '_' || r == '-' }) {
		if part == "api" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	return b.String()
}

func splitPattern(p string) (method, path string) {
	if m, rest, ok := strings.Cut(p, " "); ok {
		return m, strings.TrimSpace(rest)
	}
	return "", p
}

// Uncovered are the registered patterns no op describes.
func Uncovered(ops []Op, patterns []string) []string {
	var out []string
	for _, p := range patterns {
		if !slices.ContainsFunc(ops, func(op Op) bool { return routes(p, op) }) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// Unregistered are the ops no registered pattern routes.
func Unregistered(ops []Op, patterns []string) []string {
	var out []string
	for _, op := range ops {
		if !slices.ContainsFunc(patterns, func(p string) bool { return routes(p, op) }) {
			out = append(out, op.Method+" "+op.Path)
		}
	}
	return out
}

func routes(pattern string, op Op) bool {
	method, path := splitPattern(pattern)
	if method != "" && !strings.EqualFold(method, op.Method) {
		return false
	}
	if strings.HasSuffix(path, "/") {
		return strings.HasPrefix(op.Path, path)
	}
	return pathParam.ReplaceAllString(path, "{}") == pathParam.ReplaceAllString(op.Path, "{}")
}
