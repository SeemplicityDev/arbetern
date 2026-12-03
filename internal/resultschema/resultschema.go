// Package resultschema checks the structured result a workflow task submits against the task's JSON Schema.
package resultschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/justmike1/arbetern/internal/text"
)

const (
	// MaxBytes bounds a schema's size.
	MaxBytes    = 64 << 10
	maxProblems = 8
	maxMessage  = 200
	maxRule     = 400
	location    = "result.json"
)

var english = message.NewPrinter(language.English)

// Schema is a compiled result schema.
type Schema struct {
	raw any
	s   *jsonschema.Schema
}

type noLoader struct{}

func (noLoader) Load(u string) (any, error) {
	return nil, fmt.Errorf("%s: a result schema cannot refer to other documents", u)
}

// Compile reads raw as a JSON Schema (draft 2020-12 unless it names another) for an object.
func Compile(raw json.RawMessage) (*Schema, error) {
	if len(raw) > MaxBytes {
		return nil, fmt.Errorf("the result schema is %d bytes; at most %d", len(raw), MaxBytes)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("the result schema is not JSON: %w", err)
	}
	root, ok := doc.(map[string]any)
	if !ok || root["type"] != "object" {
		return nil, errors.New(`the result schema must be an object with "type": "object"`)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(noLoader{})
	if err := c.AddResource(location, doc); err != nil {
		return nil, fmt.Errorf("the result schema: %w", err)
	}
	s, err := c.Compile(location)
	if err != nil {
		return nil, fmt.Errorf("the result schema does not compile: %s", text.Truncate(err.Error(), maxRule))
	}
	return &Schema{raw: doc, s: s}, nil
}

// Check lists what in result breaks the schema, one line each, or nothing when it passes.
func (s *Schema) Check(result json.RawMessage) []string {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(result))
	if err != nil {
		return []string{"the result is not JSON"}
	}
	var verr *jsonschema.ValidationError
	if err := s.s.Validate(v); err == nil {
		return nil
	} else if !errors.As(err, &verr) {
		return []string{text.Truncate(err.Error(), maxMessage)}
	}
	var out []string
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(out) == maxProblems {
			return
		}
		if len(e.Causes) > 0 {
			for _, c := range e.Causes {
				walk(c)
			}
			return
		}
		line := where(e.InstanceLocation) + ": " + text.Truncate(e.ErrorKind.LocalizedString(english), maxMessage)
		if why := s.rule(e); why != "" {
			line += " (" + text.Truncate(why, maxRule) + ")"
		}
		out = append(out, line)
	}
	walk(verr)
	return out
}

func where(tokens []string) string {
	if len(tokens) == 0 {
		return "result"
	}
	return "result/" + strings.Join(tokens, "/")
}

// rule is the description nearest to the failing keyword, so an author can say in words what a rule asks for.
func (s *Schema) rule(e *jsonschema.ValidationError) string {
	var path []string
	if _, frag, ok := strings.Cut(e.SchemaURL, "#"); ok && frag != "" {
		if unescaped, err := url.PathUnescape(frag); err == nil {
			frag = unescaped
		}
		for _, tok := range strings.Split(strings.TrimPrefix(frag, "/"), "/") {
			path = append(path, strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~"))
		}
	}
	path = append(path, e.ErrorKind.KeywordPath()...)
	if _, ok := e.ErrorKind.(*kind.Not); ok {
		path = append(path, "not")
	}
	node, found := s.raw, ""
	for _, tok := range path {
		if m, ok := node.(map[string]any); ok {
			if d, ok := m["description"].(string); ok {
				found = d
			}
			node = m[tok]
			continue
		}
		list, ok := node.([]any)
		i, err := strconv.Atoi(tok)
		if !ok || err != nil || i < 0 || i >= len(list) {
			break
		}
		node = list[i]
	}
	if m, ok := node.(map[string]any); ok {
		if d, ok := m["description"].(string); ok {
			found = d
		}
	}
	return found
}
