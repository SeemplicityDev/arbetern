package sqlguard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Fingerprint identifies a statement for a record without carrying its text.
func Fingerprint(sql string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(sql)))
	return hex.EncodeToString(sum[:8])
}

// Code names the rule a statement broke.
type Code string

const (
	Refused      Code = "sql_refused"
	NotAggregate Code = "not_aggregate"
	NotLookup    Code = "not_lookup"
	NotConfig    Code = "not_config"
)

var remedies = map[Code]string{
	Refused:      "Send one read-only SELECT.",
	NotAggregate: "Return only aggregates (count, sum, avg, min, max, …) and GROUP BY keys; rows by id come from the lookup tool.",
	NotLookup:    "Read a few rows by id: filter the main table by <id column> = <value> or IN (<values>), name the columns, and join on equal columns. Use the aggregate tool for counts and anything wider.",
	NotConfig:    "Read only the configuration tables the tool lists, of one tenant, by named columns. Use the aggregate tool for anything else.",
}

// Rejection is a statement a guard refused before it reached the database.
type Rejection struct {
	Code   Code
	Detail string
}

func (r *Rejection) Error() string {
	if remedy := remedies[r.Code]; remedy != "" {
		return r.Detail + ". " + remedy
	}
	return r.Detail
}

// Reject returns a Rejection under code.
func Reject(code Code, format string, args ...any) error {
	return &Rejection{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// Checked is a statement a guard accepted.
type Checked struct {
	// SQL is the statement without its trailing semicolon, ready to be wrapped.
	SQL string
	// Tables are the schema.table (or database.table) names it reads, sorted.
	Tables []string
	// IDs counts the ids a lookup asks for.
	IDs int
}
