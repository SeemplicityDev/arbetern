package sqlguard

import "regexp"

const maxTagBytes = 64

var unsafeTagChars = regexp.MustCompile(`[^A-Za-z0-9_.:-]`)

// Tag spells s so that it cannot end the SQL comment or setting it is written into.
func Tag(s string) string {
	s = unsafeTagChars.ReplaceAllString(s, "_")
	if len(s) > maxTagBytes {
		s = s[:maxTagBytes]
	}
	if s == "" {
		return "-"
	}
	return s
}
