package access

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/tokenhash"
)

const (
	keyUseResolution = 10 * time.Minute
	keyWriteTimeout  = 20 * time.Second
	keyCatchUpEvery  = 5 * time.Second
)

var (
	keyIDRe        = regexp.MustCompile(`^[0-9a-f]{16}$`)
	errKeyUseFresh = errors.New("access: the use was recorded recently")
)

type keyRecord struct {
	APIKey
	SecretHash string `json:"secret_hash"`
}

type keyring struct {
	docs *store.Documents[keyRecord]

	// write serializes everything that changes the cached keys, refreshes included: a change that finished after a
	// newer one would put its older copy back, and a disabled key would read as enabled again.
	write sync.Mutex

	mu       sync.Mutex
	used     map[string]time.Time
	caughtUp time.Time
}

func keyDoc(id string) string { return id + ".json" }

func loadKeys(ctx context.Context, b *store.Backend) (*keyring, error) {
	k := &keyring{used: map[string]time.Time{}}
	k.docs = store.NewDocuments(b, KeysPrefix, store.FlatKeyRe, func(r *keyRecord) error {
		switch {
		case !keyIDRe.MatchString(r.ID):
			return errors.New("missing or invalid id")
		case r.SecretHash == "":
			return errors.New("missing secret hash")
		}
		return r.normalize()
	})
	if err := k.docs.Load(ctx); err != nil {
		return nil, err
	}
	return k, nil
}

func (k *keyring) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, keyWriteTimeout)
	defer cancel()
	k.write.Lock()
	defer k.write.Unlock()
	if _, err := k.docs.Refresh(ctx); err != nil && ctx.Err() == nil {
		logger.Warn("API keys not refreshed", logs.ErrAttr(err))
	}
}

// catchUp reads what other replicas stored, a few seconds apart at most, so a key is known wherever it is first used.
func (k *keyring) catchUp(ctx context.Context) {
	k.mu.Lock()
	due := time.Since(k.caughtUp) >= keyCatchUpEvery
	if due {
		k.caughtUp = time.Now()
	}
	k.mu.Unlock()
	if due {
		k.refresh(ctx)
	}
}

func (k *keyring) get(id string) (keyRecord, bool) {
	if k == nil || !keyIDRe.MatchString(id) {
		return keyRecord{}, false
	}
	// A document stored under another key's name must not stand in for that key.
	rec, ok := k.docs.Get(keyDoc(id))
	if !ok || rec.ID != id {
		return keyRecord{}, false
	}
	return *rec, true
}

func (k *keyring) findLocked(ctx context.Context, id string) (keyRecord, error) {
	if rec, ok := k.get(id); ok {
		return rec, nil
	}
	if !keyIDRe.MatchString(id) {
		return keyRecord{}, ErrKeyNotFound
	}
	rec, err := k.docs.Find(ctx, keyDoc(id))
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && rec.ID != id:
		return keyRecord{}, ErrKeyNotFound
	case err != nil:
		return keyRecord{}, fmt.Errorf("access: read API key: %w", err)
	}
	return *rec, nil
}

func (k *keyring) each(fn func(r *keyRecord)) {
	if k == nil {
		return
	}
	k.docs.Range(func(doc string, r *keyRecord) {
		if doc == keyDoc(r.ID) {
			fn(r)
		}
	})
}

func (k *keyring) list() []APIKey {
	out := []APIKey{}
	k.each(func(r *keyRecord) { out = append(out, r.clone()) })
	sortKeys(out)
	return out
}

func (k *keyring) nameTaken(name, except string) bool {
	taken := false
	k.each(func(r *keyRecord) {
		taken = taken || (r.ID != except && strings.EqualFold(r.Name, name))
	})
	return taken
}

func (k *keyring) create(ctx context.Context, draft APIKey, by string) (APIKey, string, error) {
	rec := keyRecord{APIKey: APIKey{Name: draft.Name, Description: draft.Description, Enabled: draft.Enabled, Permissions: draft.Permissions}}
	if err := rec.normalize(); err != nil {
		return APIKey{}, "", fmt.Errorf("%w: %w", ErrKeyRejected, err)
	}
	id, token, err := newKeyToken()
	if err != nil {
		return APIKey{}, "", err
	}
	rec.ID, rec.SecretHash = id, tokenhash.Sum(token)
	rec.CreatedBy, rec.CreatedAt = by, time.Now().UTC().Truncate(time.Second)
	k.write.Lock()
	defer k.write.Unlock()
	if k.nameTaken(rec.Name, "") {
		return APIKey{}, "", ErrKeyNameTaken
	}
	if err := k.docs.Create(ctx, keyDoc(id), &rec); err != nil {
		return APIKey{}, "", fmt.Errorf("access: store API key: %w", err)
	}
	return rec.clone(), token, nil
}

func (k *keyring) update(ctx context.Context, id string, p KeyPatch, by string) (before, after APIKey, err error) {
	k.write.Lock()
	defer k.write.Unlock()
	cur, err := k.findLocked(ctx, id)
	if err != nil {
		return APIKey{}, APIKey{}, err
	}
	if p.Name != nil && k.nameTaken(strings.TrimSpace(*p.Name), id) {
		return APIKey{}, APIKey{}, ErrKeyNameTaken
	}
	rec, err := k.docs.Update(ctx, keyDoc(id), func(r *keyRecord) error {
		if p.Name != nil {
			r.Name = *p.Name
		}
		if p.Description != nil {
			r.Description = *p.Description
		}
		if p.Enabled != nil {
			r.Enabled = *p.Enabled
		}
		if p.Permissions != nil {
			r.Permissions = *p.Permissions
		}
		if err := r.normalize(); err != nil {
			return fmt.Errorf("%w: %w", ErrKeyRejected, err)
		}
		r.UpdatedBy, r.UpdatedAt = by, time.Now().UTC().Truncate(time.Second)
		return nil
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return APIKey{}, APIKey{}, ErrKeyNotFound
	case errors.Is(err, ErrKeyRejected):
		return APIKey{}, APIKey{}, err
	case err != nil:
		return APIKey{}, APIKey{}, fmt.Errorf("access: store API key: %w", err)
	}
	return cur.clone(), rec.clone(), nil
}

func (k *keyring) remove(ctx context.Context, id string) (APIKey, error) {
	k.write.Lock()
	defer k.write.Unlock()
	cur, err := k.findLocked(ctx, id)
	if err != nil {
		return APIKey{}, err
	}
	if err := k.docs.Delete(ctx, keyDoc(id)); err != nil {
		return APIKey{}, fmt.Errorf("access: delete API key: %w", err)
	}
	k.mu.Lock()
	delete(k.used, id)
	k.mu.Unlock()
	return cur.clone(), nil
}

func (k *keyring) noteUse(rec keyRecord, now time.Time) {
	if now.Sub(rec.LastUsedAt) < keyUseResolution {
		return
	}
	k.mu.Lock()
	recent := now.Sub(k.used[rec.ID]) < keyUseResolution
	if !recent {
		k.used[rec.ID] = now
	}
	k.mu.Unlock()
	if recent {
		return
	}
	safego.Go("access: record API key use", func() {
		ctx, cancel := context.WithTimeout(context.Background(), keyWriteTimeout)
		defer cancel()
		k.write.Lock()
		defer k.write.Unlock()
		_, err := k.docs.Update(ctx, keyDoc(rec.ID), func(r *keyRecord) error {
			if now.Sub(r.LastUsedAt) < keyUseResolution {
				return errKeyUseFresh
			}
			r.LastUsedAt = now.UTC().Truncate(time.Second)
			return nil
		})
		if err != nil && !errors.Is(err, errKeyUseFresh) && !errors.Is(err, store.ErrNotFound) {
			logger.Warn("the use of an API key was not recorded", keyAttr(rec.ID), logs.ErrAttr(err))
		}
	})
}

func (k *keyring) nameOf(principal string) string {
	id, ok := strings.CutPrefix(principal, KeyPrefix)
	if !ok {
		return ""
	}
	rec, _ := k.get(id)
	return rec.Name
}

func (e *Engine) enabledKey(p Principal) (APIKey, bool) {
	id, ok := strings.CutPrefix(p.ID, KeyPrefix)
	if !ok || p.Kind != Key {
		return APIKey{}, false
	}
	rec, ok := e.keys.get(id)
	if !ok || !rec.Enabled {
		return APIKey{}, false
	}
	return rec.APIKey, true
}

// AuthenticateKey returns the principal of the enabled API key a token belongs to.
func (e *Engine) AuthenticateKey(ctx context.Context, token string) (Principal, error) {
	if e == nil {
		return Principal{}, ErrKeyUnknown
	}
	id, ok := keyTokenID(token)
	if !ok {
		return Principal{}, ErrKeyUnknown
	}
	rec, ok := e.keys.get(id)
	if !ok || (!rec.Enabled && tokenhash.Matches(token, rec.SecretHash)) {
		e.keys.catchUp(ctx)
		rec, ok = e.keys.get(id)
	}
	if !ok || !tokenhash.Matches(token, rec.SecretHash) {
		return Principal{}, ErrKeyUnknown
	}
	if !rec.Enabled {
		return Principal{}, ErrKeyDisabled
	}
	e.keys.noteUse(rec, time.Now())
	return rec.principal(), nil
}

// KeyPermissions returns the permission set of the enabled API key p stands for.
func (e *Engine) KeyPermissions(p Principal) (KeyPermissions, bool) {
	if e == nil {
		return KeyPermissions{}, false
	}
	k, ok := e.enabledKey(p)
	if !ok {
		return KeyPermissions{}, false
	}
	return k.Permissions.clone(), true
}

// Keys lists the API keys by name.
func (e *Engine) Keys() []APIKey {
	if e == nil {
		return []APIKey{}
	}
	return e.keys.list()
}

// Key returns one API key.
func (e *Engine) Key(id string) (APIKey, bool) {
	if e == nil {
		return APIKey{}, false
	}
	rec, ok := e.keys.get(id)
	return rec.clone(), ok
}

func (e *Engine) mayManageKeys(ctx context.Context, by Principal) bool {
	return e != nil && by.Kind == Person && e.HasRole(ctx, by, RoleAccessAdmin)
}

func (e *Engine) recordKey(by Principal, k APIKey, what string) {
	logger.Info("API key changed", keyAttr(k.ID), logs.NameAttr(k.Name), logs.ChangeAttr(what), logs.PrincipalAttr(by.ID))
	e.opts.Audit.Record(Entry{
		Kind:      AuditKey,
		Principal: by.ID,
		Allowed:   true,
		Detail:    fmt.Sprintf("API key %q (%s%s) %s", k.Name, KeyPrefix, k.ID, what),
	})
}

// CreateKey stores a new API key for an access admin and returns it with its token, which is kept nowhere.
func (e *Engine) CreateKey(ctx context.Context, draft APIKey, by Principal) (APIKey, string, error) {
	if !e.mayManageKeys(ctx, by) {
		return APIKey{}, "", ErrKeyForbidden
	}
	k, token, err := e.keys.create(ctx, draft, cmp.Or(by.Email, by.ID))
	if err != nil {
		return APIKey{}, "", err
	}
	state := "created"
	if !k.Enabled {
		state = "created disabled"
	}
	e.recordKey(by, k, state+" with "+k.Permissions.summary())
	return k, token, nil
}

func keyChanges(before, after APIKey) []string {
	var out []string
	if before.Name != after.Name {
		out = append(out, fmt.Sprintf("renamed from %q", before.Name))
	}
	if before.Enabled != after.Enabled {
		out = append(out, map[bool]string{true: "enabled", false: "disabled"}[after.Enabled])
	}
	if b, a := before.Permissions.summary(), after.Permissions.summary(); b != a {
		out = append(out, "permissions changed from "+b+" to "+a)
	}
	if before.Description != after.Description {
		out = append(out, "description changed")
	}
	return out
}

// UpdateKey changes an API key for an access admin.
func (e *Engine) UpdateKey(ctx context.Context, id string, p KeyPatch, by Principal) (APIKey, error) {
	if !e.mayManageKeys(ctx, by) {
		return APIKey{}, ErrKeyForbidden
	}
	before, after, err := e.keys.update(ctx, id, p, cmp.Or(by.Email, by.ID))
	if err != nil {
		return APIKey{}, err
	}
	if changes := keyChanges(before, after); len(changes) > 0 {
		e.recordKey(by, after, strings.Join(changes, "; "))
	}
	return after, nil
}

// DeleteKey removes an API key for an access admin; its token stops working at once on this replica.
func (e *Engine) DeleteKey(ctx context.Context, id string, by Principal) error {
	if !e.mayManageKeys(ctx, by) {
		return ErrKeyForbidden
	}
	k, err := e.keys.remove(ctx, id)
	if err != nil {
		return err
	}
	e.recordKey(by, k, "deleted")
	return nil
}

func authorizeKey(k APIKey, r Request) Decision {
	if !k.Permissions.Integrations.Allows(r.Integration, r.Action) {
		return deny("The API key %q does not hold %s access to %s; an access admin can add it to the key's permissions.", k.Name, r.Action, r.Integration)
	}
	if offChannel(k.Permissions.Channels, r) {
		return deny("The API key %q may write only to the Slack channels its permissions list; name one of them, or have an access admin add the channel.", k.Name)
	}
	return Decision{Allow: true}
}

func keyDenial() Decision {
	return deny("This API key is disabled or no longer exists, so nothing is allowed.")
}

func (e *Engine) keyStartable(pol Policy, p Principal) []string {
	k, ok := e.enabledKey(p)
	if !ok {
		return nil
	}
	var out []string
	for _, name := range k.Permissions.Start {
		if _, declared := pol.Services[name]; declared {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
