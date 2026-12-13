package access

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/store"
)

// KeysPrefix is the state prefix API keys are stored under.
const KeysPrefix = "api-keys/"

// KeyTokenPrefix starts every API key token.
const KeyTokenPrefix = "arbk_"

// Areas of the console API a key's permission set names.
const (
	AreaConsole    = "console"
	AreaSessions   = "sessions"
	AreaWorkflows  = "workflows"
	AreaDashboards = "dashboards"
	AreaProjects   = "projects"
	AreaSkills     = "skills"
	AreaConnectors = "connectors"
	AreaActivity   = "activity"
	AreaUsage      = "usage"
	AreaState      = "state"
)

const (
	maxKeyDescription = 240
	maxKeyList        = 128
)

var (
	ErrKeyNotFound  = errors.New("access: no such API key")
	ErrKeyNameTaken = errors.New("access: another API key has that name")
	ErrKeyForbidden = errors.New("access: only a signed-in access admin may manage API keys")
	ErrKeyRejected  = errors.New("access: the API key cannot be stored")
	ErrKeyUnknown   = errors.New("access: the API key is not valid")
	ErrKeyDisabled  = errors.New("access: the API key is disabled")
)

var (
	keyNameRe  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9 ._-]{0,62}[A-Za-z0-9])?$`)
	keyTokenRe = regexp.MustCompile(`^arbk_([0-9a-f]{16})\.[A-Za-z0-9_-]{43}$`)
)

// KeyArea is one area of the console API as a key can be granted it; every area can be read.
type KeyArea struct {
	ID       string `json:"id"`
	Writable bool   `json:"writable"`
	// ReadRole and WriteRole are the console roles the levels stand for, where the area has one.
	ReadRole  string `json:"read_role,omitempty"`
	WriteRole string `json:"write_role,omitempty"`
}

// No area stands for RoleAccessAdmin: a key can never change the policy or manage keys.
var keyAreas = []KeyArea{
	{ID: AreaConsole},
	{ID: AreaSessions, Writable: true},
	{ID: AreaWorkflows, Writable: true, WriteRole: RoleWorkflowAdmin},
	{ID: AreaDashboards, Writable: true, WriteRole: RoleDashboardAdmin},
	{ID: AreaProjects, Writable: true, WriteRole: RoleProjectAdmin},
	{ID: AreaSkills, Writable: true, WriteRole: RoleSkillAdmin},
	{ID: AreaConnectors, Writable: true, WriteRole: RoleConnectorAdmin},
	{ID: AreaActivity},
	{ID: AreaUsage},
	{ID: AreaState, ReadRole: RoleStateViewer},
}

// KeyAreas lists the API areas a key can be granted, in the order the console shows them.
func KeyAreas() []KeyArea { return slices.Clone(keyAreas) }

// KeyPermissions is everything an API key may do; what it does not list is denied.
type KeyPermissions struct {
	// API is the level the key holds on each area of the console API; write includes read.
	API map[string]Action `json:"api,omitempty"`
	// Start lists the services whose workflow runs and dashboard renders the key may start.
	Start []string `json:"start,omitempty"`
	// Integrations are what the sessions the key opens may reach.
	Integrations Grant `json:"integrations,omitzero"`
	// Channels, when set, are the only Slack channels those sessions may write to.
	Channels []string `json:"channels,omitempty"`
}

// Allows reports whether the key holds the level on the API area.
func (p KeyPermissions) Allows(area string, level Action) bool {
	held := p.API[area]
	return held == Write || (level == Read && held == Read)
}

// Roles are the console roles the key's API levels stand for.
func (p KeyPermissions) Roles() []string {
	var out []string
	for _, a := range keyAreas {
		if a.ReadRole != "" && p.Allows(a.ID, Read) {
			out = append(out, a.ReadRole)
		}
		if a.WriteRole != "" && p.Allows(a.ID, Write) {
			out = append(out, a.WriteRole)
		}
	}
	return out
}

func (p KeyPermissions) clone() KeyPermissions {
	return KeyPermissions{
		API:          maps.Clone(p.API),
		Start:        slices.Clone(p.Start),
		Integrations: Grant{Read: slices.Clone(p.Integrations.Read), Write: slices.Clone(p.Integrations.Write)},
		Channels:     slices.Clone(p.Channels),
	}
}

func checkKeyList(where string, list []string) error {
	if len(list) > maxKeyList {
		return fmt.Errorf("%s: at most %d entries, got %d", where, maxKeyList, len(list))
	}
	return nil
}

func (p KeyPermissions) normalized() (KeyPermissions, error) {
	var out KeyPermissions
	for id, level := range p.API {
		i := slices.IndexFunc(keyAreas, func(a KeyArea) bool { return a.ID == id })
		switch {
		case i < 0:
			return out, fmt.Errorf("permissions.api: %q is not an API area", id)
		case level != Read && level != Write:
			return out, fmt.Errorf("permissions.api.%s: %q is not a level (use read or write)", id, level)
		case level == Write && !keyAreas[i].Writable:
			return out, fmt.Errorf("permissions.api.%s: the area can only be read", id)
		}
		if out.API == nil {
			out.API = map[string]Action{}
		}
		out.API[id] = level
	}
	out.Start = normalize(p.Start)
	for _, name := range out.Start {
		if strings.HasPrefix(name, ServicePrefix) || !serviceRe.MatchString(name) {
			return out, fmt.Errorf("permissions.start: %q is not a service name", name)
		}
	}
	out.Integrations = NewGrant(p.Integrations.Read, p.Integrations.Write)
	out.Channels = normalize(p.Channels)
	for _, err := range []error{
		checkKeyList("permissions.start", out.Start),
		checkKeyList("permissions.integrations", out.Integrations.Read),
		checkKeyList("permissions.channels", out.Channels),
		checkIntegrations("permissions.integrations.read", out.Integrations.Read),
		checkIntegrations("permissions.integrations.write", out.Integrations.Write),
		checkChannels("permissions.channels", out.Channels),
	} {
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (p KeyPermissions) summary() string {
	var parts []string
	areas := make([]string, 0, len(p.API))
	for _, a := range keyAreas {
		if level, ok := p.API[a.ID]; ok {
			areas = append(areas, a.ID+"="+string(level))
		}
	}
	add := func(label string, list []string) {
		if len(list) > 0 {
			parts = append(parts, label+" "+strings.Join(list, ", "))
		}
	}
	add("api", areas)
	add("start", p.Start)
	read := slices.DeleteFunc(slices.Clone(p.Integrations.Read), func(id string) bool { return slices.Contains(p.Integrations.Write, id) })
	add("read", read)
	add("write", p.Integrations.Write)
	add("channels", p.Channels)
	if len(parts) == 0 {
		return "no permissions"
	}
	return strings.Join(parts, "; ")
}

// APIKey is a console API credential with a permission set of its own; its token is never stored.
type APIKey struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Enabled     bool           `json:"enabled"`
	Permissions KeyPermissions `json:"permissions"`
	CreatedBy   string         `json:"created_by,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedBy   string         `json:"updated_by,omitempty"`
	UpdatedAt   time.Time      `json:"updated_at,omitzero"`
	// LastUsedAt is when the key last authenticated a request, to within keyUseResolution.
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
}

// KeyPatch carries the fields an update may change; nil means unchanged, and Permissions replaces the whole set.
type KeyPatch struct {
	Name        *string         `json:"name"`
	Description *string         `json:"description"`
	Enabled     *bool           `json:"enabled"`
	Permissions *KeyPermissions `json:"permissions"`
}

// KeyLabel is how an API key is named wherever its work is attributed.
func KeyLabel(name string) string { return name + " API key" }

func (k APIKey) principal() Principal {
	return Principal{Kind: Key, ID: KeyPrefix + k.ID, Name: KeyLabel(k.Name)}
}

func (k APIKey) clone() APIKey {
	k.Permissions = k.Permissions.clone()
	return k
}

func (k *APIKey) normalize() error {
	k.Name = strings.TrimSpace(k.Name)
	k.Description = strings.TrimSpace(k.Description)
	switch {
	case !keyNameRe.MatchString(k.Name):
		return errors.New("name: 1 to 64 letters, digits, spaces and . _ -, starting and ending with a letter or digit")
	case len(k.Description) > maxKeyDescription:
		return fmt.Errorf("description: at most %d characters", maxKeyDescription)
	}
	perms, err := k.Permissions.normalized()
	if err != nil {
		return err
	}
	k.Permissions = perms
	return nil
}

func sortKeys(list []APIKey) {
	sort.Slice(list, func(i, j int) bool {
		if a, b := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name); a != b {
			return a < b
		}
		return list[i].ID < list[j].ID
	})
}

// The id is the token's public half, so a token names its key without a search.
func newKeyToken() (id, token string, err error) {
	if id, err = store.NewID(); err != nil {
		return "", "", err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", "", err
	}
	return id, KeyTokenPrefix + id + "." + base64.RawURLEncoding.EncodeToString(secret), nil
}

func keyTokenID(token string) (string, bool) {
	m := keyTokenRe.FindStringSubmatch(token)
	if m == nil {
		return "", false
	}
	return m[1], true
}
