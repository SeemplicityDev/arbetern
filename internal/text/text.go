// Package text holds small string helpers shared across packages.
package text

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Ellipsis is appended by Truncate when it shortens a string.
const Ellipsis = "…"

// Truncate shortens s to at most max bytes, appending Ellipsis when it cuts.
// The cut lands on a rune boundary, so the result is always valid UTF-8 even
// when max falls inside a multi-byte sequence.
func Truncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	if max <= len(Ellipsis) {
		return trimToRune(s, max)
	}
	return trimToRune(s, max-len(Ellipsis)) + Ellipsis
}

// TruncateRunes is Truncate with max counted in characters.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + Ellipsis
}

// TruncatePlain shortens s to at most max bytes on a rune boundary and adds
// no marker. Use it where the caller supplies its own suffix.
func TruncatePlain(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	return trimToRune(s, max)
}

// TruncateStart shortens s to at most max bytes by cutting its start on a rune boundary, prefixing Ellipsis when it cuts.
func TruncateStart(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	if max <= len(Ellipsis) {
		return tailFromRune(s, max)
	}
	return Ellipsis + tailFromRune(s, max-len(Ellipsis))
}

func trimToRune(s string, n int) string {
	if n >= len(s) {
		return s
	}
	// UTF-8 puts a rune start within UTFMax-1 bytes; further back the input is
	// not text, and the cut stays where it was asked for.
	for i := n; i >= 0 && n-i < utf8.UTFMax; i-- {
		if i == 0 || utf8.RuneStart(s[i]) {
			return s[:i]
		}
	}
	return s[:n]
}

func tailFromRune(s string, n int) string {
	if n >= len(s) {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

// FirstNonBlank returns the first value that is not blank, with surrounding space trimmed.
func FirstNonBlank(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// OneLine puts s on one line without control characters and cuts it to max characters.
func OneLine(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}
