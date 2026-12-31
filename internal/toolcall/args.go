// Package toolcall is what every way into arbetern's tools shares: reading a call's arguments, naming what the call
// reaches, and describing tools that are not in a model's tool list.
package toolcall

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/justmike1/arbetern/access"
)

var (
	jsonNull    = json.RawMessage("null")
	emptySchema = json.RawMessage(`{"type":"object","properties":{}}`)
)

// SchemaOrEmpty returns the schema of a tool's arguments, or an empty one in place of none and of one that is not JSON.
func SchemaOrEmpty(schema json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(schema)) == 0 || !json.Valid(schema) {
		return emptySchema
	}
	return schema
}

// FoldKey spells an argument's name the way a tool's decoder matches it, without regard to case.
func FoldKey(k string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		low := r
		for c := unicode.SimpleFold(r); c != r; c = unicode.SimpleFold(c) {
			low = min(low, c)
		}
		return low
	}, k))
}

// Canonical rewrites the arguments so that what is authorised is byte for byte what runs; names that differ only in case, which a decoder reads as one, are refused.
func Canonical(raw json.RawMessage) (args json.RawMessage, fields map[string]json.RawMessage, ok bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, nil, false
	}
	fields = make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		f := FoldKey(k)
		if _, twice := fields[f]; twice {
			return nil, nil, false
		}
		fields[f] = v
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, nil, false
	}
	return out, fields, true
}

// Inner reads the arguments a call carries for another tool; a model may send them as the text of an object in place of the object.
func Inner(raw json.RawMessage) json.RawMessage {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, jsonNull) {
		return json.RawMessage("{}")
	}
	var text string
	if raw[0] == '"' && json.Unmarshal(raw, &text) == nil {
		return json.RawMessage(text)
	}
	return raw
}

func stringArg(fields map[string]json.RawMessage, names ...string) (value string, ok bool) {
	for _, name := range names {
		raw, present := fields[name]
		if !present || bytes.Equal(bytes.TrimSpace(raw), jsonNull) {
			continue
		}
		var v string
		if json.Unmarshal(raw, &v) != nil {
			return "", false
		}
		v = strings.TrimSpace(v)
		switch {
		case v == "":
		case value != "" && v != value:
			return "", false
		default:
			value = v
		}
	}
	return value, true
}

// Resources names the channel and the repository a call reaches; linked is the channel in a link it carries, own the one it means when it names none.
func Resources(fields map[string]json.RawMessage, linked, own string) (res map[string]string, ok bool) {
	res = map[string]string{}
	channel, ok := stringArg(fields, "channel", "channel_id")
	if !ok {
		return nil, false
	}
	switch {
	case linked == "":
	case channel != "" && channel != linked:
		return nil, false
	default:
		channel = linked
	}
	if channel == "" {
		channel = own
	}
	if channel != "" {
		res[access.ResourceChannel] = channel
	}
	repo, ok := stringArg(fields, "repo", "repository")
	if !ok {
		return nil, false
	}
	owner, ok := stringArg(fields, "owner")
	if !ok {
		return nil, false
	}
	switch named, _, full := strings.Cut(repo, "/"); {
	case repo == "":
	case full && owner != "" && !strings.EqualFold(named, owner):
		return nil, false
	case !full && owner != "":
		res[access.ResourceRepo] = owner + "/" + repo
	default:
		res[access.ResourceRepo] = repo
	}
	return res, true
}
