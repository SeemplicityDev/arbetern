package sessions

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"strings"
)

const idPrefix = "arb_"

var idRe = regexp.MustCompile(`^arb_[0-9a-f]{32}$`)

// NewCredentials mints a session id and its token; the id is the token's public half.
func NewCredentials() (id, token string, err error) {
	b := make([]byte, 16+32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	id = idPrefix + hex.EncodeToString(b[:16])
	return id, id + "." + base64.RawURLEncoding.EncodeToString(b[16:]), nil
}

// ValidID reports whether id has the shape of a session id.
func ValidID(id string) bool { return idRe.MatchString(id) }

// TokenID returns the session id a token names.
func TokenID(token string) (string, bool) {
	id, secret, ok := strings.Cut(token, ".")
	if !ok || secret == "" || !ValidID(id) {
		return "", false
	}
	return id, true
}

// HashToken is how a token is kept at rest; its secret is 32 random bytes, so a fast hash is enough.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func tokenMatches(token, hash string) bool {
	want, err := hex.DecodeString(hash)
	if err != nil || len(want) != sha256.Size {
		return false
	}
	got := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(got[:], want) == 1
}
