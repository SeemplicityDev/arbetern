package text

import (
	"regexp"
	"strings"
)

var placeholderRE = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_]+)\s*\}\}`)

// Placeholders returns the distinct {{NAME}} names in s in first-seen order; names that differ only in case are one.
func Placeholders(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range placeholderRE.FindAllStringSubmatch(s, -1) {
		if k := strings.ToUpper(m[1]); !seen[k] {
			seen[k] = true
			out = append(out, m[1])
		}
	}
	return out
}

// FillPlaceholders replaces each {{NAME}} that names a key of values, ignoring case, and leaves the others as they are.
func FillPlaceholders(s string, values map[string]string) string {
	if len(values) == 0 {
		return s
	}
	return placeholderRE.ReplaceAllStringFunc(s, func(tok string) string {
		name := placeholderRE.FindStringSubmatch(tok)[1]
		for k, v := range values {
			if strings.EqualFold(k, name) {
				return v
			}
		}
		return tok
	})
}
