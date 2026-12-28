package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/internal/sqlguard"
	"github.com/justmike1/arbetern/internal/sqlguard/pgguard"
)

// contentArgs names, per tool, the arguments that carry third-party content rather than control data: cell values,
// file names, search terms. A record of the call keeps their shape, so it still says what was done, and drops what was said.
var contentArgs = map[string][]string{
	ToolSheetsAppendRow:    {"rows", "targets"},
	ToolSheetsReadRange:    {"range", "ranges"},
	ToolDriveFindFile:      {"names", "name_contains"},
	ToolDriveCopyFile:      {"source", "new_name"},
	ToolDocument360Search:  {"query", "queries"},
	ToolFigmaGetComponents: {"query"},
}

// SQL is recorded by its fingerprint: a statement can carry the values it filters by.
var sqlArgs = map[string]func(string) string{
	ToolPostgresAggregate:   pgguard.Fingerprint,
	ToolPostgresLookup:      pgguard.Fingerprint,
	ToolPostgresConfig:      pgguard.Fingerprint,
	ToolClickHouseAggregate: sqlguard.Fingerprint,
	ToolClickHouseLookup:    sqlguard.Fingerprint,
	ToolClickHouseEstimate:  sqlguard.Fingerprint,
	ToolDatabricksQuery:     sqlguard.Fingerprint,
	ToolDatabricksAggregate: pgguard.Fingerprint,
}

// argText is the scalar value a tool reads for name, found as its decoder finds it: by a case-insensitive key match.
func argText(args, name string) (string, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return "", false
	}
	var raw json.RawMessage
	for k, v := range fields {
		if !strings.EqualFold(k, name) {
			continue
		}
		if raw != nil {
			return "", false
		}
		raw = v
	}
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) == 0 || string(raw) == "null":
		return "", true
	case raw[0] == '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false
		}
		return strings.TrimSpace(s), true
	case raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9'):
		return string(raw), true
	}
	return "", false
}

// RecordArgs renders a call's arguments for a record of the call, with content-bearing values replaced by their shape.
func RecordArgs(name, argsJSON string) string {
	if fingerprint, ok := sqlArgs[name]; ok {
		return recordSQL(argsJSON, fingerprint)
	}
	keys, ok := contentArgs[name]
	if !ok {
		return argsJSON
	}
	var raw map[string]any
	// Arguments that do not parse were usually cut mid-value, which is the payload this exists to keep out.
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return fmt.Sprintf("<%d bytes, unparsed>", len(argsJSON))
	}
	// encoding/json reads a field under its name in any letter case, so a record has to find it the same way.
	for k, v := range raw {
		if i := slices.IndexFunc(keys, func(name string) bool { return strings.EqualFold(name, k) }); i >= 0 {
			raw[k] = argShape(keys[i], v)
		}
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(raw); err != nil {
		return fmt.Sprintf("<%d bytes, unrenderable>", len(argsJSON))
	}
	return strings.TrimRight(buf.String(), "\n")
}

func argShape(key string, v any) string {
	switch t := v.(type) {
	case []any:
		if key != "targets" {
			return fmt.Sprintf("<%d items redacted>", len(t))
		}
		rows := 0
		for _, el := range t {
			if m, ok := el.(map[string]any); ok {
				if r, ok := m["rows"].([]any); ok {
					rows += len(r)
				}
			}
		}
		return fmt.Sprintf("<%d targets, %d rows redacted>", len(t), rows)
	case string:
		return fmt.Sprintf("<%d chars redacted>", len(t))
	case nil:
		return "<null>"
	default:
		return "<redacted>"
	}
}

func recordSQL(argsJSON string, fingerprint func(string) string) string {
	var raw map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return fmt.Sprintf("<%d bytes, unparsed>", len(argsJSON))
	}
	for k, v := range raw {
		if sql, ok := v.(string); ok && strings.EqualFold(k, "sql") {
			raw[k] = fmt.Sprintf("<fingerprint %s, %d chars>", fingerprint(sql), len(sql))
		}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return fmt.Sprintf("<%d bytes, unrenderable>", len(argsJSON))
	}
	return string(b)
}
