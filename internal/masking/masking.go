// Package masking replaces identifying and secret values with a keyed hash, so equal values still hash alike.
package masking

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Prefix starts every hash.
const Prefix = "m:"

// MinKeyBytes is the shortest key New accepts.
const MinKeyBytes = 32

// Rules says what to mask.
type Rules struct {
	// Columns are name patterns, case-insensitive and matched anywhere in a name, whose whole value is masked.
	Columns []string
	// Values are patterns replaced wherever they appear in text, by name.
	Values map[string]string
	// Keep are exact names, case-insensitive, that Columns would match but that hold nothing personal.
	Keep []string
}

type compiled struct {
	columns []*regexp.Regexp
	values  []*regexp.Regexp
	keep    map[string]bool
}

// Masker masks with one key. It is safe for concurrent use.
type Masker struct {
	key []byte
	compiled
}

// Check reports a pattern in r that does not compile.
func Check(r Rules) error {
	_, err := compile(r)
	return err
}

func compile(r Rules) (compiled, error) {
	c := compiled{keep: map[string]bool{}}
	for _, p := range r.Columns {
		re, err := regexp.Compile("(?i)" + p)
		if err != nil {
			return compiled{}, fmt.Errorf("column pattern %q: %w", p, err)
		}
		c.columns = append(c.columns, re)
	}
	names := make([]string, 0, len(r.Values))
	for name := range r.Values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		re, err := regexp.Compile(r.Values[name])
		if err != nil {
			return compiled{}, fmt.Errorf("value pattern %s: %w", name, err)
		}
		c.values = append(c.values, re)
	}
	for _, k := range r.Keep {
		c.keep[strings.ToLower(k)] = true
	}
	return c, nil
}

// New returns a Masker hashing with key.
func New(key []byte, r Rules) (*Masker, error) {
	if len(key) < MinKeyBytes {
		return nil, errors.New("the masking key must be at least 32 bytes")
	}
	c, err := compile(r)
	if err != nil {
		return nil, err
	}
	return &Masker{key: key, compiled: c}, nil
}

// Hash returns the keyed hash of s.
func (m *Masker) Hash(s string) string {
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(s))
	return Prefix + hex.EncodeToString(mac.Sum(nil))[:16]
}

// SensitiveName reports whether a column of this name is masked whole.
func (m *Masker) SensitiveName(name string) bool {
	lower := strings.ToLower(name)
	if m.keep[lower] {
		return false
	}
	for _, re := range m.columns {
		if re.MatchString(lower) {
			return true
		}
	}
	return false
}

// Text replaces every value pattern found in s by its hash.
func (m *Masker) Text(s string) string {
	for _, re := range m.values {
		s = re.ReplaceAllStringFunc(s, m.Hash)
	}
	return s
}
