package sessions

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/justmike1/arbetern/internal/tokenhash"
)

const idPrefix = "arb_"

var (
	idRe    = regexp.MustCompile(`^arb_[0-9a-f]{32}$`)
	anyIDRe = regexp.MustCompile(`\barb_[0-9a-f]{32}\b`)
)

// NewCredentials mints a session id and its token; the id is the token's public half.
func NewCredentials() (id, token string, err error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	id = idPrefix + hex.EncodeToString(b)
	token, err = newToken(id)
	return id, token, err
}

func newToken(id string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return id + "." + base64.RawURLEncoding.EncodeToString(b), nil
}

// ValidID reports whether id has the shape of a session id.
func ValidID(id string) bool { return idRe.MatchString(id) }

// FindID returns the first session id in text, such as the address of a session's page.
func FindID(text string) (string, bool) {
	id := anyIDRe.FindString(text)
	return id, id != ""
}

// PagePath is where the console shows a session.
func PagePath(id string) string { return "/ui/session/" + id }

// TokenID returns the session id a token names.
func TokenID(token string) (string, bool) {
	id, secret, ok := strings.Cut(token, ".")
	if !ok || secret == "" || !ValidID(id) {
		return "", false
	}
	return id, true
}

// HashToken is how a token is kept at rest.
func HashToken(token string) string { return tokenhash.Sum(token) }
