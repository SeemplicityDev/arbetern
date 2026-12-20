package access

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/tokenhash"
)

// State prefixes desktop devices and their one-time sign-in codes are stored under.
const DevicesPrefix, DeviceCodesPrefix = "desktop/devices/", "desktop/codes/"

// Prefixes of the two tokens a desktop device holds.
const DeviceAccessPrefix, DeviceRefreshPrefix = "arbd_", "arbr_"

const (
	defaultDeviceAccessTTL   = time.Hour
	defaultDeviceRefreshIdle = 30 * 24 * time.Hour
	defaultDeviceRefreshMax  = 90 * 24 * time.Hour
	defaultDevicesPerPerson  = 10

	deviceGrace          = 60 * time.Second
	maxLostRefreshes     = 4
	deviceCodeTTL        = 60 * time.Second
	deviceCodeKept       = 10 * time.Minute
	deviceCodesPerPerson = 5
	deviceSecretBytes    = 32
	maxDeviceName        = 64
	defaultDeviceName    = "Mac"
)

var (
	ErrDeviceOff       = errors.New("access: desktop sign-in is turned off")
	ErrDeviceRequest   = errors.New("access: the sign-in request is not valid")
	ErrDeviceCode      = errors.New("access: the sign-in code is not valid")
	ErrDeviceUnknown   = errors.New("access: the device is not signed in")
	ErrDeviceExpired   = errors.New("access: the device's sign-in has expired")
	ErrDeviceLimit     = errors.New("access: too many devices or sign-ins under way")
	ErrDeviceForbidden = errors.New("access: only a signed-in person may link a device, and only its owner or an access admin may remove it")
	ErrDeviceNotFound  = errors.New("access: no such device")

	// errDeviceBusy is temporary: nothing was decided about the token, so the caller must not treat it as a refusal.
	errDeviceBusy   = errors.New("access: too many device lookups right now, try again shortly")
	errDeviceMoved  = errors.New("access: the device changed during the update")
	errDeviceReused = errors.New("access: an old refresh token was presented")
)

var (
	deviceIDRe       = regexp.MustCompile(`^[0-9a-f]{16}$`)
	deviceHashRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	deviceCodeKeyRe  = regexp.MustCompile(`^[0-9a-f]{64}\.json$`)
	deviceAccessRe   = regexp.MustCompile(`^arbd_([0-9a-f]{16})\.[A-Za-z0-9_-]{43}$`)
	deviceRefreshRe  = regexp.MustCompile(`^arbr_([0-9a-f]{16})\.[A-Za-z0-9_-]{43}$`)
	deviceSecretRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	deviceStateRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	deviceVerifierRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
	deviceVersionRe  = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,32}$`)
	devicePlatforms  = []string{"macos", "windows", "linux"}
)

// DeviceOptions configures sign-in for the desktop app; zero durations and limits take the defaults.
type DeviceOptions struct {
	Enabled      bool
	AccessTTL    time.Duration
	RefreshIdle  time.Duration
	RefreshMax   time.Duration
	MaxPerPerson int
}

func (o DeviceOptions) withDefaults() DeviceOptions {
	if o.AccessTTL <= 0 {
		o.AccessTTL = defaultDeviceAccessTTL
	}
	if o.RefreshIdle <= 0 {
		o.RefreshIdle = defaultDeviceRefreshIdle
	}
	if o.RefreshMax <= 0 {
		o.RefreshMax = defaultDeviceRefreshMax
	}
	if o.MaxPerPerson <= 0 {
		o.MaxPerPerson = defaultDevicesPerPerson
	}
	return o
}

// Device is one installation of the desktop app signed in as a person; its tokens are never stored.
type Device struct {
	ID         string    `json:"id"`
	Person     string    `json:"person"`
	Email      string    `json:"email"`
	Name       string    `json:"name"`
	Platform   string    `json:"platform"`
	AppVersion string    `json:"app_version"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
	ExpiresAt  time.Time `json:"expires_at"`
	IdleUntil  time.Time `json:"idle_until"`
}

// DeviceRequest is what the desktop app asks a signed-in browser to approve.
type DeviceRequest struct {
	Challenge  string
	State      string
	Name       string
	Platform   string
	AppVersion string
	Port       int
}

// DeviceTokens are the tokens handed to a device once; only their hashes are kept.
type DeviceTokens struct {
	Access         string
	AccessExpires  time.Time
	Refresh        string
	RefreshExpires time.Time
}

func deviceRequestErr(what string) error { return fmt.Errorf("%w: %s", ErrDeviceRequest, what) }

func (q DeviceRequest) cleaned() (DeviceRequest, error) {
	q.Name = cleanDeviceName(q.Name)
	switch {
	case !deviceSecretRe.MatchString(q.Challenge):
		return q, deviceRequestErr("challenge: 43 base64url characters, the S256 challenge of the verifier")
	case q.Port < 1024 || q.Port > 65535:
		return q, deviceRequestErr("port: 1024 to 65535")
	case !deviceStateRe.MatchString(q.State):
		return q, deviceRequestErr("state: 1 to 128 letters, digits, _ and -")
	case q.Platform != "" && !slices.Contains(devicePlatforms, q.Platform):
		return q, deviceRequestErr("platform: " + strings.Join(devicePlatforms, ", ") + " or empty")
	case q.AppVersion != "" && !deviceVersionRe.MatchString(q.AppVersion):
		return q, deviceRequestErr("app_version: 1 to 32 letters, digits and . + -")
	}
	return q, nil
}

func cleanDeviceName(raw string) string {
	spaced := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(raw, ""))
	name := strings.Join(strings.Fields(spaced), " ")
	if utf8.RuneCountInString(name) > maxDeviceName {
		name = strings.TrimSpace(string([]rune(name)[:maxDeviceName]))
	}
	return cmp.Or(name, defaultDeviceName)
}

type tokenStanding int

const (
	tokenForeign tokenStanding = iota
	tokenCurrent
	// tokenPrevious is the token a rotation replaced less than deviceGrace ago; tokenRetired is the same token after that.
	tokenPrevious
	tokenRetired
)

func standing(token, current, previous string, rotatedAt, now time.Time) tokenStanding {
	switch {
	case tokenhash.Matches(token, current):
		return tokenCurrent
	case !tokenhash.Matches(token, previous):
		return tokenForeign
	case now.Sub(rotatedAt) < deviceGrace:
		return tokenPrevious
	}
	return tokenRetired
}

type deviceRecord struct {
	Device
	AccessHash      string    `json:"access_hash"`
	AccessUntil     time.Time `json:"access_until"`
	RefreshHash     string    `json:"refresh_hash"`
	PrevAccessHash  string    `json:"prev_access_hash,omitempty"`
	PrevRefreshHash string    `json:"prev_refresh_hash,omitempty"`
	RotatedAt       time.Time `json:"rotated_at,omitzero"`
	// LostRefreshHashes are refresh tokens a retry replaced before they were ever presented; one that turns up later
	// means two parties held the device's tokens.
	LostRefreshHashes []string `json:"lost_refresh_hashes,omitempty"`
}

func deviceDoc(id string) string { return id + ".json" }

func validDevice(r *deviceRecord) error {
	switch {
	case !deviceIDRe.MatchString(r.ID):
		return errors.New("missing or invalid id")
	case r.Person == "":
		return errors.New("missing person")
	case !deviceHashRe.MatchString(r.AccessHash) || !deviceHashRe.MatchString(r.RefreshHash):
		return errors.New("missing token hash")
	case r.CreatedAt.IsZero() || r.ExpiresAt.IsZero() || r.IdleUntil.IsZero():
		return errors.New("missing dates")
	}
	return nil
}

func (r deviceRecord) access(token string, now time.Time) tokenStanding {
	return standing(token, r.AccessHash, r.PrevAccessHash, r.RotatedAt, now)
}

func (r deviceRecord) refresh(token string, now time.Time) tokenStanding {
	held := standing(token, r.RefreshHash, r.PrevRefreshHash, r.RotatedAt, now)
	if held == tokenForeign && slices.ContainsFunc(r.LostRefreshHashes, func(h string) bool { return tokenhash.Matches(token, h) }) {
		return tokenRetired
	}
	return held
}

func (r deviceRecord) lapsed(now time.Time) bool {
	return !now.Before(r.ExpiresAt) || !now.Before(r.IdleUntil)
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// rotate replaces both tokens. A retry was made with the previous refresh token: that token stays the previous one, so
// the grace keeps running from the rotation whose answer was lost, and the token that rotation issued is kept as lost.
func (r *deviceRecord) rotate(now time.Time, o DeviceOptions, retry bool) (DeviceTokens, error) {
	access, err := newDeviceToken(DeviceAccessPrefix, r.ID)
	if err != nil {
		return DeviceTokens{}, err
	}
	refresh, err := newDeviceToken(DeviceRefreshPrefix, r.ID)
	if err != nil {
		return DeviceTokens{}, err
	}
	switch {
	case retry:
		r.LostRefreshHashes = append(r.LostRefreshHashes, r.RefreshHash)
		if extra := len(r.LostRefreshHashes) - maxLostRefreshes; extra > 0 {
			r.LostRefreshHashes = slices.Delete(r.LostRefreshHashes, 0, extra)
		}
	case r.RefreshHash != "":
		r.PrevAccessHash, r.PrevRefreshHash, r.RotatedAt = r.AccessHash, r.RefreshHash, now.UTC()
	}
	r.AccessHash, r.RefreshHash = tokenhash.Sum(access), tokenhash.Sum(refresh)
	r.LastUsedAt = now.UTC().Truncate(time.Second)
	r.IdleUntil = earlier(r.LastUsedAt.Add(o.RefreshIdle), r.ExpiresAt)
	r.AccessUntil = earlier(now.UTC().Add(o.AccessTTL), r.IdleUntil)
	return DeviceTokens{Access: access, AccessExpires: r.AccessUntil, Refresh: refresh, RefreshExpires: r.IdleUntil}, nil
}

type deviceCode struct {
	Hash       string    `json:"hash"`
	Person     string    `json:"person"`
	Email      string    `json:"email,omitempty"`
	Challenge  string    `json:"challenge"`
	Port       int       `json:"port"`
	Name       string    `json:"name"`
	Platform   string    `json:"platform,omitempty"`
	AppVersion string    `json:"app_version,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	// Used marks a code a redemption has claimed; the claim is a conditional write, which only one replica can win.
	Used bool `json:"used,omitempty"`
}

func deviceCodeDoc(code string) string { return tokenhash.Sum(code) + ".json" }

func validDeviceCode(c *deviceCode) error {
	switch {
	case !deviceHashRe.MatchString(c.Hash):
		return errors.New("missing or invalid hash")
	case c.Person == "" || c.CreatedAt.IsZero():
		return errors.New("missing person or date")
	}
	return nil
}

func deviceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (c deviceCode) redeems(code, verifier string, port int, now time.Time) bool {
	fresh := !c.Used && now.Sub(c.CreatedAt) < deviceCodeTTL
	held := tokenhash.Matches(code, c.Hash)
	proven := subtle.ConstantTimeCompare([]byte(deviceChallenge(verifier)), []byte(c.Challenge)) == 1
	return fresh && held && proven && port == c.Port
}

func newDeviceSecret() (string, error) {
	secret := make([]byte, deviceSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(secret), nil
}

func newDeviceToken(prefix, id string) (string, error) {
	secret, err := newDeviceSecret()
	if err != nil {
		return "", err
	}
	return prefix + id + "." + secret, nil
}

func deviceTokenID(re *regexp.Regexp, token string) (string, bool) {
	m := re.FindStringSubmatch(token)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func newDeviceRecord(c deviceCode, now time.Time, o DeviceOptions) (deviceRecord, DeviceTokens, error) {
	id, err := store.NewID()
	if err != nil {
		return deviceRecord{}, DeviceTokens{}, err
	}
	created := now.UTC().Truncate(time.Second)
	rec := deviceRecord{Device: Device{
		ID: id, Person: c.Person, Email: c.Email, Name: c.Name, Platform: c.Platform, AppVersion: c.AppVersion,
		CreatedAt: created, ExpiresAt: created.Add(o.RefreshMax),
	}}
	tokens, err := rec.rotate(now, o, false)
	return rec, tokens, err
}
