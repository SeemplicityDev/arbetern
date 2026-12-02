package postgres

var conditions = map[string]string{
	"0A000": "feature_not_supported", "21000": "cardinality_violation", "22001": "string_data_right_truncation",
	"22003": "numeric_value_out_of_range", "22004": "null_value_not_allowed", "22007": "invalid_datetime_format",
	"22008": "datetime_field_overflow", "22012": "division_by_zero", "22018": "invalid_character_value_for_cast",
	"22023": "invalid_parameter_value", "2201B": "invalid_regular_expression", "2202E": "array_subscript_error",
	"22P02": "invalid_text_representation", "22032": "invalid_json_text", "25006": "read_only_sql_transaction",
	"28000": "invalid_authorization_specification", "28P01": "invalid_password", "3D000": "invalid_catalog_name",
	"3F000": "invalid_schema_name", "40001": "serialization_failure", "40P01": "deadlock_detected",
	"42501": "insufficient_privilege", "42601": "syntax_error", "42602": "invalid_name", "42701": "duplicate_column",
	"42702": "ambiguous_column", "42703": "undefined_column", "42704": "undefined_object", "42725": "ambiguous_function",
	"42803": "grouping_error", "42804": "datatype_mismatch", "42809": "wrong_object_type", "42846": "cannot_coerce",
	"42883": "undefined_function", "42P01": "undefined_table", "42P02": "undefined_parameter",
	"42P09": "ambiguous_alias", "42P10": "invalid_column_reference", "42P18": "indeterminate_datatype",
	"42P20": "windowing_error", "53100": "disk_full", "53200": "out_of_memory", "53300": "too_many_connections",
	"54000": "program_limit_exceeded", "54001": "statement_too_complex", "55P03": "lock_not_available",
	"57014": "query_canceled", "57P01": "admin_shutdown",
}

var classes = map[string]string{
	"08": "connection_exception", "0A": "feature_not_supported", "21": "cardinality_violation", "22": "data_exception",
	"23": "integrity_constraint_violation", "25": "invalid_transaction_state", "28": "invalid_authorization_specification",
	"3D": "invalid_catalog_name", "3F": "invalid_schema_name", "40": "transaction_rollback",
	"42": "syntax_error_or_access_rule_violation", "53": "insufficient_resources", "54": "program_limit_exceeded",
	"55": "object_not_in_prerequisite_state", "57": "operator_intervention", "58": "system_error", "XX": "internal_error",
}

// conditionName returns PostgreSQL's name for a SQLSTATE, or its class's name when the code itself is not listed.
func conditionName(code string) string {
	if name, ok := conditions[code]; ok {
		return name
	}
	if len(code) >= 2 {
		if name, ok := classes[code[:2]]; ok {
			return name
		}
	}
	return "error"
}
