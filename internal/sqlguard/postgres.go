package sqlguard

import (
	"errors"
	"fmt"
	"regexp"
)

var postgres = Rules{
	Lead: map[string]bool{
		"SELECT": true, "WITH": true, "VALUES": true, "TABLE": true, "SHOW": true, "EXPLAIN": true,
	},
	Mutating: map[string]bool{
		"INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true, "INTO": true, "CREATE": true, "ALTER": true,
		"DROP": true, "TRUNCATE": true, "GRANT": true, "REVOKE": true, "COPY": true, "CALL": true, "EXECUTE": true,
	},
	AllowedDesc:   "SELECT / WITH / VALUES / TABLE / SHOW / EXPLAIN",
	ForbiddenDesc: "INSERT / UPDATE / DELETE / MERGE / CREATE / ALTER / DROP",
}

// A read-only transaction does not stop these functions; matching the raw text also refuses a call hidden in a string.
var postgresSideEffectRe = regexp.MustCompile(`(?i)"?\b(pg_terminate_backend|pg_cancel_backend|pg_reload_conf|pg_rotate_logfile|pg_promote|pg_switch_wal|pg_create_restore_point|pg_backup_start|pg_backup_stop|pg_start_backup|pg_stop_backup|pg_stat_reset\w*|pg_stat_statements_reset|pg_(?:try_)?advisory\w*|pg_notify|pg_logical_emit_message|pg_\w*replication_(?:slot|origin)\w*|pg_read_(?:binary_)?file|pg_ls_\w+|pg_stat_file|pg_file_\w+|lo_\w+|dblink\w*|set_config|query_to_xml\w*|cursor_to_xml\w*)\b"?\s*\(`)

var unicodeIdentifierRe = regexp.MustCompile(`(?i)\bU&"`)

// ValidatePostgres rejects PostgreSQL unless it is one read-only statement calling no function with outside effects.
func ValidatePostgres(sql string) error {
	if err := postgres.Validate(sql); err != nil {
		return err
	}
	if err := singleStatement(sql); err != nil {
		return err
	}
	if unicodeIdentifierRe.MatchString(sql) {
		return errors.New(`identifiers written as U&"…" are not allowed`)
	}
	if m := postgresSideEffectRe.FindStringSubmatch(sql); m != nil {
		return fmt.Errorf("%s() is not allowed: it has effects outside the read-only transaction", m[1])
	}
	return nil
}
