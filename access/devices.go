package access

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/tokenhash"
)

const (
	deviceMissTTL      = 5 * time.Second
	deviceReloadRate   = 20
	deviceGoneKept     = 10 * time.Minute
	deviceMoveAttempts = 3
)

type deviceRing struct {
	backend *store.Backend
	docs    *store.Documents[deviceRecord]
	codes   *store.Documents[deviceCode]
	clock   func() time.Time

	// write serializes everything that changes the cached devices, refreshes included, for the reason keyring gives.
	// reload stays outside it so that looking up a device never waits for a write.
	write sync.Mutex

	mu       sync.Mutex
	used     map[string]time.Time
	missed   map[string]time.Time
	gone     map[string]time.Time
	budget   float64
	budgetAt time.Time
	caughtUp time.Time
}

func loadDevices(ctx context.Context, b *store.Backend) (*deviceRing, error) {
	r := &deviceRing{
		backend: b,
		clock:   time.Now,
		used:    map[string]time.Time{},
		missed:  map[string]time.Time{},
		gone:    map[string]time.Time{},
		budget:  deviceReloadRate,
	}
	r.docs = store.NewDocuments(b, DevicesPrefix, store.FlatKeyRe, validDevice)
	r.codes = store.NewDocuments(b, DeviceCodesPrefix, deviceCodeKeyRe, validDeviceCode)
	if err := r.docs.Load(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *deviceRing) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, keyWriteTimeout)
	defer cancel()
	r.write.Lock()
	defer r.write.Unlock()
	if _, err := r.docs.Refresh(ctx); err != nil {
		if ctx.Err() == nil {
			logger.Warn("desktop devices not refreshed", logs.ErrAttr(err))
		}
		return
	}
	now := r.clock()
	var lapsed []deviceRecord
	r.each(func(d *deviceRecord) {
		if d.lapsed(now) {
			lapsed = append(lapsed, *d)
		}
	})
	for _, d := range lapsed {
		switch err := r.drop(ctx, d.ID, now); {
		case err == nil:
			logger.Info("desktop device removed: its sign-in expired", deviceAttr(d.ID), logs.UserAttr(d.Person))
		case !errors.Is(err, store.ErrReadOnly) && ctx.Err() == nil:
			logger.Warn("an expired desktop device could not be removed", deviceAttr(d.ID), logs.ErrAttr(err))
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.caughtUp = now
	forget(r.used, now, keyUseResolution)
	forget(r.missed, now, deviceMissTTL)
	forget(r.gone, now, deviceGoneKept)
}

// catchUp reads what other replicas stored, a few seconds apart at most, so a list shows a device linked elsewhere.
func (r *deviceRing) catchUp(now time.Time) {
	r.mu.Lock()
	due := now.Sub(r.caughtUp) >= keyCatchUpEvery
	if due {
		r.caughtUp = now
	}
	r.mu.Unlock()
	if due {
		r.refresh(context.Background())
	}
}

func forget(m map[string]time.Time, now time.Time, after time.Duration) {
	for id, at := range m {
		if now.Sub(at) >= after {
			delete(m, id)
		}
	}
}

func (r *deviceRing) get(id string) (deviceRecord, bool) {
	if r == nil || !deviceIDRe.MatchString(id) {
		return deviceRecord{}, false
	}
	rec, ok := r.docs.Get(deviceDoc(id))
	if !ok || rec.ID != id {
		return deviceRecord{}, false
	}
	return *rec, true
}

func (r *deviceRing) each(fn func(d *deviceRecord)) {
	if r == nil {
		return
	}
	r.docs.Range(func(doc string, d *deviceRecord) {
		if doc == deviceDoc(d.ID) {
			fn(d)
		}
	})
}

func (r *deviceRing) list(person string, now time.Time) []Device {
	out := []Device{}
	r.each(func(d *deviceRecord) {
		if (person == "" || d.Person == person) && !d.lapsed(now) {
			out = append(out, d.Device)
		}
	})
	slices.SortFunc(out, func(a, b Device) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

func (r *deviceRing) miss(id string, now time.Time) {
	r.mu.Lock()
	r.missed[id] = now
	r.mu.Unlock()
}

func (r *deviceRing) isGone(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, gone := r.gone[id]
	return gone
}

// mayReload spends one bucket read from a budget of deviceReloadRate a second; sure skips the memory of recent misses.
func (r *deviceRing) mayReload(id string, now time.Time, sure bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, gone := r.gone[id]; gone {
		return ErrDeviceUnknown
	}
	if at, ok := r.missed[id]; ok && !sure && now.Sub(at) < deviceMissTTL {
		return ErrDeviceUnknown
	}
	if since := now.Sub(r.budgetAt); since > 0 {
		r.budget = min(deviceReloadRate, r.budget+since.Seconds()*deviceReloadRate)
		r.budgetAt = now
	}
	if r.budget < 1 {
		return errDeviceBusy
	}
	r.budget--
	return nil
}

func (r *deviceRing) reload(ctx context.Context, id string, now time.Time, sure bool) (deviceRecord, error) {
	if err := r.mayReload(id, now, sure); err != nil {
		return deviceRecord{}, err
	}
	rec, err := r.docs.Reload(ctx, deviceDoc(id))
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && rec.ID != id:
		r.miss(id, now)
		return deviceRecord{}, ErrDeviceUnknown
	case err != nil:
		return deviceRecord{}, fmt.Errorf("access: read device %s: %w", id, err)
	}
	// A device this replica removed while the read was under way must not come back with it.
	if r.isGone(id) {
		_ = r.docs.Delete(ctx, deviceDoc(id))
		return deviceRecord{}, ErrDeviceUnknown
	}
	return *rec, nil
}

// settled returns the cached device when ok accepts it, and the stored one otherwise.
func (r *deviceRing) settled(ctx context.Context, id string, now time.Time, ok func(deviceRecord) bool) (deviceRecord, error) {
	rec, known := r.get(id)
	if known && ok(rec) {
		return rec, nil
	}
	return r.reload(ctx, id, now, known)
}

func (r *deviceRing) drop(ctx context.Context, id string, now time.Time) error {
	if err := r.docs.Delete(ctx, deviceDoc(id)); err != nil {
		return fmt.Errorf("access: delete device: %w", err)
	}
	r.mu.Lock()
	delete(r.used, id)
	r.gone[id] = now
	r.mu.Unlock()
	return nil
}

func (r *deviceRing) count(person string, now time.Time) int {
	n := 0
	r.each(func(d *deviceRecord) {
		if d.Person == person && !d.lapsed(now) {
			n++
		}
	})
	return n
}

func (r *deviceRing) authorize(ctx context.Context, by Principal, q DeviceRequest, o DeviceOptions) (string, error) {
	r.write.Lock()
	defer r.write.Unlock()
	now := r.clock()
	// A device removed on another replica a moment ago must not hold the person at the limit until the next refresh.
	if r.count(by.ID, now) >= o.MaxPerPerson {
		if _, err := r.docs.Refresh(ctx); err != nil {
			return "", fmt.Errorf("access: read devices: %w", err)
		}
		if r.count(by.ID, now) >= o.MaxPerPerson {
			return "", ErrDeviceLimit
		}
	}
	if _, err := r.codes.Refresh(ctx); err != nil {
		return "", fmt.Errorf("access: read sign-in codes: %w", err)
	}
	var old []string
	pending := 0
	r.codes.Range(func(doc string, c *deviceCode) {
		switch age := now.Sub(c.CreatedAt); {
		case age >= deviceCodeKept:
			old = append(old, doc)
		case c.Person == by.ID && !c.Used && age < deviceCodeTTL:
			pending++
		}
	})
	for _, doc := range old {
		if err := r.codes.Delete(ctx, doc); err != nil && !errors.Is(err, store.ErrReadOnly) {
			logger.Warn("an old sign-in code could not be removed", logs.ErrAttr(err))
			break
		}
	}
	if pending >= deviceCodesPerPerson {
		return "", ErrDeviceLimit
	}
	code, err := newDeviceSecret()
	if err != nil {
		return "", err
	}
	rec := deviceCode{
		Hash: tokenhash.Sum(code), Person: by.ID, Email: by.Email, Challenge: q.Challenge, Port: q.Port,
		Name: q.Name, Platform: q.Platform, AppVersion: q.AppVersion, CreatedAt: now.UTC(),
	}
	if err := r.codes.Create(ctx, rec.Hash+".json", &rec); err != nil {
		return "", fmt.Errorf("access: store sign-in code: %w", err)
	}
	return code, nil
}

// redeem answers ErrDeviceCode for every failure; what went wrong in storage is only logged.
func (r *deviceRing) redeem(ctx context.Context, code, verifier string, port int, o DeviceOptions) (deviceRecord, DeviceTokens, error) {
	refuse := func(why string, err error) (deviceRecord, DeviceTokens, error) {
		if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrConflict) {
			logger.Warn("a sign-in code could not be redeemed", logs.ReasonAttr(why), logs.ErrAttr(err))
		}
		return deviceRecord{}, DeviceTokens{}, ErrDeviceCode
	}
	if !deviceSecretRe.MatchString(code) || !deviceVerifierRe.MatchString(verifier) {
		return refuse("", nil)
	}
	key := DeviceCodesPrefix + deviceCodeDoc(code)
	held, tag, err := store.GetJSON[deviceCode](ctx, r.backend, key)
	if err != nil {
		return refuse("read", err)
	}
	now := r.clock()
	if !held.redeems(code, verifier, port, now) {
		return refuse("", nil)
	}
	r.write.Lock()
	defer r.write.Unlock()
	if r.count(held.Person, now) >= o.MaxPerPerson {
		logger.Warn("a sign-in code was refused: the person holds as many devices as one may", logs.UserAttr(held.Person), logs.LimitAttr(o.MaxPerPerson))
		return refuse("", nil)
	}
	// Deleting a missing object succeeds, so a delete alone cannot tell two replicas apart: the conditional write
	// that marks the code used is what only one of them wins, and the delete that follows removes the marked code.
	held.Used = true
	if tag, err = store.PutJSON(ctx, r.backend, key, held, store.Condition{IfMatch: tag}); err != nil {
		return refuse("claim", err)
	}
	if err := r.backend.Delete(ctx, key, tag); errors.Is(err, store.ErrConflict) {
		return refuse("", nil)
	} else if err != nil {
		logger.Warn("a redeemed sign-in code could not be removed", logs.ErrAttr(err))
	}
	rec, tokens, err := newDeviceRecord(*held, now, o)
	if err != nil {
		return refuse("new device", err)
	}
	if err := r.docs.Create(ctx, deviceDoc(rec.ID), &rec); err != nil {
		return refuse("store device", err)
	}
	return rec, tokens, nil
}

func (r *deviceRing) rotate(ctx context.Context, token string, o DeviceOptions) (deviceRecord, DeviceTokens, error) {
	fail := func(err error) (deviceRecord, DeviceTokens, error) { return deviceRecord{}, DeviceTokens{}, err }
	id, ok := deviceTokenID(deviceRefreshRe, token)
	if !ok {
		return fail(ErrDeviceUnknown)
	}
	r.write.Lock()
	defer r.write.Unlock()
	now := r.clock()
	// Only a live device presenting its current token is taken from the cache; every other answer, the removal of
	// the device among them, is decided on what the bucket holds.
	rec, err := r.settled(ctx, id, now, func(d deviceRecord) bool {
		return d.refresh(token, now) == tokenCurrent && !d.lapsed(now)
	})
	if err != nil {
		return fail(err)
	}
	for range deviceMoveAttempts {
		switch held := rec.refresh(token, now); {
		case held == tokenForeign:
			return fail(ErrDeviceUnknown)
		case held == tokenRetired:
			if err := r.drop(ctx, id, now); err != nil {
				return fail(err)
			}
			return rec, DeviceTokens{}, errDeviceReused
		case rec.lapsed(now):
			if err := r.drop(ctx, id, now); err != nil {
				return fail(err)
			}
			return fail(ErrDeviceExpired)
		}
		var tokens DeviceTokens
		next, err := r.docs.Update(ctx, deviceDoc(id), func(d *deviceRecord) error {
			held := d.refresh(token, now)
			if (held != tokenCurrent && held != tokenPrevious) || d.lapsed(now) {
				return errDeviceMoved
			}
			var err error
			tokens, err = d.rotate(now, o, held == tokenPrevious)
			return err
		})
		switch {
		case err == nil:
			return *next, tokens, nil
		case errors.Is(err, store.ErrNotFound):
			return fail(ErrDeviceUnknown)
		case !errors.Is(err, errDeviceMoved):
			return fail(fmt.Errorf("access: store device: %w", err))
		}
		// Update re-read the document before it refused, so the cached copy is the stored one.
		if rec, ok = r.get(id); !ok {
			return fail(ErrDeviceUnknown)
		}
	}
	return fail(errDeviceBusy)
}

func (r *deviceRing) signOut(ctx context.Context, token string) (deviceRecord, error) {
	id, ok := deviceTokenID(deviceRefreshRe, token)
	if !ok {
		return deviceRecord{}, ErrDeviceUnknown
	}
	r.write.Lock()
	defer r.write.Unlock()
	now := r.clock()
	held := func(d deviceRecord) bool { return d.refresh(token, now) != tokenForeign }
	rec, err := r.settled(ctx, id, now, held)
	if err != nil {
		return deviceRecord{}, err
	}
	if !held(rec) {
		return deviceRecord{}, ErrDeviceUnknown
	}
	if err := r.drop(ctx, id, now); err != nil {
		return deviceRecord{}, err
	}
	return rec, nil
}

func (r *deviceRing) authenticate(ctx context.Context, token string) (deviceRecord, error) {
	id, ok := deviceTokenID(deviceAccessRe, token)
	if !ok {
		return deviceRecord{}, ErrDeviceUnknown
	}
	now := r.clock()
	rec, ok := r.get(id)
	if !ok || rec.access(token, now) == tokenForeign {
		var err error
		if rec, err = r.reload(ctx, id, now, false); err != nil {
			return deviceRecord{}, err
		}
	}
	switch held := rec.access(token, now); {
	case held == tokenForeign:
		r.miss(id, now)
		return deviceRecord{}, ErrDeviceUnknown
	case held == tokenRetired, rec.lapsed(now), held == tokenCurrent && !now.Before(rec.AccessUntil):
		return deviceRecord{}, ErrDeviceExpired
	}
	r.noteUse(rec, now)
	return rec, nil
}

func (r *deviceRing) noteUse(rec deviceRecord, now time.Time) {
	if now.Sub(rec.LastUsedAt) < keyUseResolution {
		return
	}
	r.mu.Lock()
	recent := now.Sub(r.used[rec.ID]) < keyUseResolution
	if !recent {
		r.used[rec.ID] = now
	}
	r.mu.Unlock()
	if recent {
		return
	}
	safego.Go("access: record device use", func() {
		ctx, cancel := context.WithTimeout(context.Background(), keyWriteTimeout)
		defer cancel()
		r.write.Lock()
		defer r.write.Unlock()
		if r.isGone(rec.ID) {
			return
		}
		_, err := r.docs.Update(ctx, deviceDoc(rec.ID), func(d *deviceRecord) error {
			if now.Sub(d.LastUsedAt) < keyUseResolution {
				return errKeyUseFresh
			}
			d.LastUsedAt = now.UTC().Truncate(time.Second)
			return nil
		})
		if err != nil && !errors.Is(err, errKeyUseFresh) && !errors.Is(err, store.ErrNotFound) {
			logger.Warn("the use of a desktop device was not recorded", deviceAttr(rec.ID), logs.ErrAttr(err))
		}
	})
}

// DevicesEnabled reports whether the desktop app may sign in.
func (e *Engine) DevicesEnabled() bool { return e != nil && e.opts.Devices.Enabled }

func (e *Engine) recordDevice(by string, d Device, what string) {
	logger.Info("desktop device changed", deviceAttr(d.ID), logs.NameAttr(d.Name), logs.UserAttr(d.Person), logs.ChangeAttr(what))
	owner := ""
	if by != d.Person {
		owner = " of " + d.Person
	}
	e.opts.Audit.Record(Entry{
		Kind:      AuditDevice,
		Principal: by,
		Device:    d.ID,
		Allowed:   true,
		Detail:    fmt.Sprintf("desktop device %q%s %s", d.Name, owner, what),
	})
}

// AuthorizeDevice lets a signed-in person approve the desktop app's request and returns its one-time code.
func (e *Engine) AuthorizeDevice(ctx context.Context, by Principal, req DeviceRequest) (code string, err error) {
	if !e.DevicesEnabled() {
		return "", ErrDeviceOff
	}
	if by.Kind != Person || by.IsZero() {
		return "", ErrDeviceForbidden
	}
	if req, err = req.cleaned(); err != nil {
		return "", err
	}
	return e.devices.authorize(ctx, by, req, e.opts.Devices)
}

// RedeemDevice trades a one-time code and its verifier for a new device and its tokens.
func (e *Engine) RedeemDevice(ctx context.Context, code, verifier string, port int) (Device, DeviceTokens, error) {
	if !e.DevicesEnabled() {
		return Device{}, DeviceTokens{}, ErrDeviceOff
	}
	rec, tokens, err := e.devices.redeem(ctx, code, verifier, port, e.opts.Devices)
	if err != nil {
		return Device{}, DeviceTokens{}, err
	}
	e.recordDevice(rec.Person, rec.Device, "linked")
	return rec.Device, tokens, nil
}

// RefreshDevice rotates both tokens of the device a refresh token belongs to.
func (e *Engine) RefreshDevice(ctx context.Context, refreshToken string) (Device, DeviceTokens, error) {
	if !e.DevicesEnabled() {
		return Device{}, DeviceTokens{}, ErrDeviceOff
	}
	rec, tokens, err := e.devices.rotate(ctx, refreshToken, e.opts.Devices)
	switch {
	case errors.Is(err, errDeviceReused):
		e.recordDevice(rec.Person, rec.Device, "revoked: an old refresh token was presented")
		return Device{}, DeviceTokens{}, ErrDeviceUnknown
	case err != nil:
		return Device{}, DeviceTokens{}, err
	}
	return rec.Device, tokens, nil
}

// AuthenticateDevice returns the person an access token acts for, resolved anew on every call, and the device.
func (e *Engine) AuthenticateDevice(ctx context.Context, accessToken string) (Principal, Device, error) {
	if !e.DevicesEnabled() {
		return Principal{}, Device{}, ErrDeviceOff
	}
	rec, err := e.devices.authenticate(ctx, accessToken)
	if err != nil {
		return Principal{}, Device{}, err
	}
	p, err := e.Principal(ctx, rec.Person)
	if err != nil {
		return Principal{}, Device{}, fmt.Errorf("access: the person device %s belongs to: %w", rec.ID, err)
	}
	return p, rec.Device, nil
}

// SignOutDevice removes the device a refresh token belongs to; it works while sign-in is turned off.
func (e *Engine) SignOutDevice(ctx context.Context, refreshToken string) error {
	if e == nil {
		return ErrDeviceUnknown
	}
	rec, err := e.devices.signOut(ctx, refreshToken)
	if err != nil {
		return err
	}
	e.recordDevice(rec.Person, rec.Device, "signed out")
	return nil
}

// Devices lists the signed-in devices of a person, or of everyone when person is empty, newest first.
func (e *Engine) Devices(person string) []Device {
	if e == nil {
		return []Device{}
	}
	now := e.devices.clock()
	e.devices.catchUp(now)
	return e.devices.list(person, now)
}

// RevokeDevice removes a device for its owner or an access admin; its tokens stop working at once on this replica.
func (e *Engine) RevokeDevice(ctx context.Context, id string, by Principal) error {
	if e == nil || !deviceIDRe.MatchString(id) {
		return ErrDeviceNotFound
	}
	if by.Kind != Person || by.IsZero() {
		return ErrDeviceForbidden
	}
	r := e.devices
	rec, err := r.settled(ctx, id, r.clock(), func(deviceRecord) bool { return true })
	switch {
	case errors.Is(err, ErrDeviceUnknown):
		return ErrDeviceNotFound
	case err != nil:
		return err
	}
	if by.ID != rec.Person && !e.HasRole(ctx, by, RoleAccessAdmin) {
		return ErrDeviceForbidden
	}
	r.write.Lock()
	defer r.write.Unlock()
	if err := r.drop(ctx, id, r.clock()); err != nil {
		return err
	}
	e.recordDevice(by.ID, rec.Device, "revoked")
	return nil
}
