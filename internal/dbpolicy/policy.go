// Package dbpolicy holds a deployment's rules for database data; its lists extend the defaults here, never replace them.
package dbpolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/internal/masking"
)

// DefaultRowsPerHour is how many rows one caller may look up per hour unless the deployment says otherwise.
const DefaultRowsPerHour = 200

// Enum-like labels that say what kind of thing a row is, not what someone wrote or owns.
var defaultSafeText = []string{
	"status", "state", "type", "kind", "category", "severity", "priority", "currency",
	".+_type", ".+_status", ".+_state", ".+_category", ".+_kind", "is_.+", "has_.+",
}

var defaultMasking = masking.Rules{
	Columns: []string{
		"email", "e_mail", "phone", "mobile", "(^|_)(first|last|full|display|user|given|family|middle)_?name($|_)",
		"^name$", "username", "address", "street", "zip_?code", "postal", "(^|_)ip($|_|_?addr)", "token", "secret",
		"password", "passwd", "(^|_)(api|access|private|secret|signing|encryption)_?key($|_)", "credential",
		"(^|_)ssn($|_)", "birth", "(^|_)dob($|_)", "iban", "card_?number", "session",
	},
	Values: map[string]string{
		"email":          `[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`,
		"jwt":            `eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}`,
		"aws_access_key": `\b(AKIA|ASIA)[A-Z0-9]{16}\b`,
		"bearer":         `(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{16,}`,
		"private_key":    `-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`,
		"ipv4":           `\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`,
	},
	Keep: []string{"schema_name", "table_name", "column_name", "file_name", "host_name"},
}

// Policy is the deployment's document, as JSON.
type Policy struct {
	// SharedSchemas are PostgreSQL schemas that hold no single tenant's data.
	SharedSchemas []string `json:"shared_schemas,omitempty"`
	// SharedDatabases are ClickHouse databases that hold no single tenant's data.
	SharedDatabases []string `json:"shared_databases,omitempty"`
	// IDColumn matches the columns a lookup may filter by, case-insensitively; empty means id and *_id.
	IDColumn   string     `json:"id_column,omitempty"`
	Lookup     Lookup     `json:"lookup"`
	Masking    Masking    `json:"masking"`
	Config     Config     `json:"config"`
	Diagnose   Diagnose   `json:"diagnose"`
	Databricks Databricks `json:"databricks"`

	idColumn *regexp.Regexp
	safeText []*regexp.Regexp
	denied   map[string][]*regexp.Regexp
}

// Lookup says how much a caller may look up and which text columns come back unmasked.
type Lookup struct {
	RowsPerHour int `json:"rows_per_hour,omitempty"`
	// SafeText are whole column names, case-insensitive regular expressions, of text shown as is.
	SafeText []string `json:"safe_text,omitempty"`
}

// Masking adds to the default masking rules.
type Masking struct {
	Columns []string          `json:"columns,omitempty"`
	Values  map[string]string `json:"values,omitempty"`
	Keep    []string          `json:"keep,omitempty"`
}

// Config names the configuration tables the config tool may read.
type Config struct {
	// Tenant names tables found in each tenant schema.
	Tenant []string `json:"tenant,omitempty"`
	// Shared names schema.table tables outside the tenant schemas.
	Shared []string `json:"shared,omitempty"`
	// DeniedColumns maps a Tenant or Shared name to column patterns no statement may name.
	DeniedColumns map[string][]string `json:"denied_columns,omitempty"`
}

// Diagnose shapes the slow-query view.
type Diagnose struct {
	// CompanionPrefixes name databases a tenant's statements may read beside the tenant's own.
	CompanionPrefixes []string `json:"companion_database_prefixes,omitempty"`
}

// Databricks names the workspaces whose data comes back only as schema and aggregates.
type Databricks struct {
	// Workspaces maps the connection name a tool call uses to the workspace's URL.
	Workspaces map[string]string `json:"workspaces,omitempty"`
	// Catalogs are the Unity Catalog catalogs a statement may read there.
	Catalogs []string `json:"catalogs,omitempty"`
}

// Load parses raw, the deployment's JSON document; an empty raw yields the defaults.
func Load(raw string) (*Policy, error) {
	p := &Policy{}
	if strings.TrimSpace(raw) != "" {
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(p); err != nil {
			return nil, fmt.Errorf("database policy: %w", err)
		}
	}
	if p.Lookup.RowsPerHour <= 0 {
		p.Lookup.RowsPerHour = DefaultRowsPerHour
	}
	var err error
	if p.IDColumn != "" {
		if p.idColumn, err = regexp.Compile("(?i)^(?:" + p.IDColumn + ")$"); err != nil {
			return nil, fmt.Errorf("database policy: id_column: %w", err)
		}
	}
	for _, s := range append(slices.Clone(defaultSafeText), p.Lookup.SafeText...) {
		re, err := regexp.Compile("(?i)^(?:" + s + ")$")
		if err != nil {
			return nil, fmt.Errorf("database policy: lookup.safe_text %q: %w", s, err)
		}
		p.safeText = append(p.safeText, re)
	}
	p.denied = map[string][]*regexp.Regexp{}
	for table, patterns := range p.Config.DeniedColumns {
		for _, s := range patterns {
			re, err := regexp.Compile("(?i)" + s)
			if err != nil {
				return nil, fmt.Errorf("database policy: config.denied_columns %s %q: %w", table, s, err)
			}
			p.denied[strings.ToLower(table)] = append(p.denied[strings.ToLower(table)], re)
		}
	}
	if len(p.Databricks.Workspaces) > 0 && len(p.Databricks.Catalogs) == 0 {
		return nil, errors.New("database policy: databricks.catalogs: name the catalogs the workspaces are read in")
	}
	if err := masking.Check(p.MaskingRules()); err != nil {
		return nil, fmt.Errorf("database policy: masking: %w", err)
	}
	return p, nil
}

// IDColumnPattern returns the lookup id-column pattern, nil for the guards' default.
func (p *Policy) IDColumnPattern() *regexp.Regexp { return p.idColumn }

// SafeText reports whether a text column's values come back from a lookup as they are.
func (p *Policy) SafeText(column string) bool {
	for _, re := range p.safeText {
		if re.MatchString(column) {
			return true
		}
	}
	return false
}

// DeniedColumns returns the compiled config.denied_columns.
func (p *Policy) DeniedColumns() map[string][]*regexp.Regexp { return p.denied }

// HasConfigTables reports whether the deployment names any configuration table.
func (p *Policy) HasConfigTables() bool { return len(p.Config.Tenant)+len(p.Config.Shared) > 0 }

// MaskingRules returns the default masking rules extended by the deployment's.
func (p *Policy) MaskingRules() masking.Rules {
	values := maps.Clone(defaultMasking.Values)
	maps.Copy(values, p.Masking.Values)
	return masking.Rules{
		Columns: append(slices.Clone(defaultMasking.Columns), p.Masking.Columns...),
		Values:  values,
		Keep:    append(slices.Clone(defaultMasking.Keep), p.Masking.Keep...),
	}
}
