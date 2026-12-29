package access

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
)

var (
	ErrConflict  = errors.New("access: the policy was changed by someone else")
	ErrForbidden = errors.New("access: only an access admin may change the policy")
	ErrInvalid   = errors.New("access: the policy is not valid")

	errNoBackend   = errors.New("access: a state backend is required")
	errNoDirectory = errors.New("access: no directory is configured")
	errNotPerson   = errors.New("access: not a person")
	errDeactivated = errors.New("access: the account is deactivated")
	errNoSuchUser  = errors.New("access: no workspace member has that email")
)

const (
	defaultTTL     = 5 * time.Minute
	defaultRefresh = time.Minute
	slackChannels  = "slack"
)

// Identity is what the directory knows about one Slack user.
type Identity struct {
	ID       string
	Email    string
	Name     string
	Title    string
	Timezone string
	Bot      bool
	Guest    bool
	Stranger bool
	Deleted  bool
}

// Directory answers identity and membership questions, normally from Slack.
type Directory interface {
	User(ctx context.Context, slackID string) (Identity, error)
	UserByEmail(ctx context.Context, email string) (Identity, error)
	InGroup(ctx context.Context, slackID, groupID string) (bool, error)
	InChannel(ctx context.Context, slackID, channelID string) (bool, error)
}

// Deriver asks one integration whether the person holds the access themselves.
type Deriver interface {
	Check(ctx context.Context, p Principal, r Request) (allow bool, err error)
}

// Options configures an Engine; BootstrapAdmins is the only source of RoleAccessAdmin.
type Options struct {
	BootstrapAdmins []string
	PrincipalTTL    time.Duration
	MembershipTTL   time.Duration
	OnShadow        func(p Principal, r Request, guardrail, derived bool)
	Audit           *Audit
	Devices         DeviceOptions
}

// Engine answers every access question from the org guardrail; anything it cannot verify is denied.
type Engine struct {
	backend *store.Backend
	dir     Directory
	opts    Options
	cache   *lookups
	flights singleflight.Group
	keys    *keyring
	devices *deviceRing

	write sync.Mutex

	mu       sync.RWMutex
	policy   Policy
	etag     string
	seen     string
	derivers map[string]Deriver
}

// New loads the guardrail from the state backend; a missing document denies everything.
func New(ctx context.Context, b *store.Backend, dir Directory, opts Options) (*Engine, error) {
	if b == nil {
		return nil, errNoBackend
	}
	for _, s := range opts.BootstrapAdmins {
		if s == SubjectAll || !validSubject(s) {
			return nil, fmt.Errorf("access: bootstrap admin %q must be a group, user, email or domain subject", s)
		}
	}
	if opts.PrincipalTTL <= 0 {
		opts.PrincipalTTL = defaultTTL
	}
	if opts.MembershipTTL <= 0 {
		opts.MembershipTTL = defaultTTL
	}
	opts.BootstrapAdmins = slices.Clone(opts.BootstrapAdmins)
	opts.Devices = opts.Devices.withDefaults()
	e := &Engine{backend: b, dir: dir, opts: opts, cache: newLookups(), seen: "unread", derivers: map[string]Deriver{}}
	l, err := e.load(ctx)
	if err != nil {
		return nil, fmt.Errorf("access: load policy: %w", err)
	}
	e.adopt(l)
	if e.keys, err = loadKeys(ctx, b); err != nil {
		return nil, fmt.Errorf("access: load API keys: %w", err)
	}
	opts.Audit.nameKeys(e.keys.nameOf)
	if e.devices, err = loadDevices(ctx, b); err != nil {
		return nil, fmt.Errorf("access: load devices: %w", err)
	}
	if dir == nil {
		logger.Warn("no directory configured: every person is denied")
	}
	return e, nil
}

type loaded struct {
	policy  Policy
	etag    string
	exists  bool
	invalid error
}

func (e *Engine) load(ctx context.Context) (loaded, error) {
	body, tag, err := e.backend.Get(ctx, PolicyKey)
	if errors.Is(err, store.ErrNotFound) {
		return loaded{}, nil
	}
	if err != nil {
		return loaded{}, err
	}
	l := loaded{etag: tag, exists: true}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	err = dec.Decode(&l.policy)
	if err == nil {
		if _, more := dec.Token(); more != io.EOF {
			err = errors.New("unexpected data after the document")
		}
	}
	if err != nil {
		l.policy, l.invalid = Policy{}, fmt.Errorf("decode: %w", err)
		return l, nil
	}
	l.invalid = Validate(l.policy)
	return l, nil
}

func (e *Engine) adopt(l loaded) {
	token := "missing"
	switch {
	case l.invalid != nil:
		token = "invalid:" + l.etag
	case l.exists:
		token = "ok:" + l.etag
	}
	e.mu.Lock()
	if token == e.seen {
		e.mu.Unlock()
		return
	}
	e.seen = token
	switch {
	case l.invalid != nil:
		logger.Error("the stored policy was rejected, keeping the version in use", policyVersionAttr(e.policy.Version), logs.ErrAttr(l.invalid))
	case !l.exists:
		e.policy, e.etag = Policy{}, ""
		logger.Warn("no policy is stored: everything is denied until one is saved", logs.ObjectAttr(PolicyKey))
	default:
		e.policy, e.etag = l.policy, l.etag
		logger.Info("policy loaded", policyVersionAttr(l.policy.Version))
	}
	e.mu.Unlock()
	e.cache.dropPrincipals()
}

func (e *Engine) snapshot() Policy {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.policy
}

// Policy returns a copy of the guardrail in force.
func (e *Engine) Policy() Policy {
	if e == nil {
		return Policy{}
	}
	return e.snapshot().clone()
}

// Refresh re-reads the stored policy; a document that fails validation keeps the previous one.
func (e *Engine) Refresh(ctx context.Context) error {
	if e == nil {
		return errNoBackend
	}
	e.write.Lock()
	defer e.write.Unlock()
	l, err := e.load(ctx)
	if err != nil {
		return fmt.Errorf("access: refresh policy: %w", err)
	}
	e.adopt(l)
	return l.invalid
}

// StartRefresh re-reads the policy, the API keys and the desktop devices on a ticker so edits made on other replicas arrive here.
func (e *Engine) StartRefresh(ctx context.Context, interval time.Duration) {
	if e == nil {
		return
	}
	if interval <= 0 {
		interval = defaultRefresh
	}
	safego.Tick(ctx, "access: refresh API keys", interval, func() { e.keys.refresh(ctx) })
	safego.Tick(ctx, "access: refresh devices", interval, func() { e.devices.refresh(ctx) })
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := e.Refresh(ctx); err != nil && ctx.Err() == nil {
					logger.Error("the policy could not be refreshed", logs.ErrAttr(err))
				}
			}
		}
	}()
}

// CatchUp takes over the policy, the API keys and the desktop devices as stored before the call.
func (e *Engine) CatchUp(ctx context.Context) error {
	if e == nil {
		return errNoBackend
	}
	var err error
	steps := []func(){func() { err = e.Refresh(ctx) }, func() { e.keys.refresh(ctx) }, func() { e.devices.refresh(ctx) }}
	safego.Each("access: catch up", len(steps), len(steps), func(i int) { steps[i]() })
	return err
}

// SetPolicy stores the next policy for an access admin; next.Version must be the version it was edited from.
func (e *Engine) SetPolicy(ctx context.Context, next Policy, by Principal) (Policy, error) {
	if e == nil {
		return Policy{}, errNoBackend
	}
	if !e.HasRole(ctx, by, RoleAccessAdmin) {
		return Policy{}, ErrForbidden
	}
	if err := Validate(next); err != nil {
		return Policy{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	e.write.Lock()
	defer e.write.Unlock()
	l, err := e.load(ctx)
	if err != nil {
		return Policy{}, fmt.Errorf("access: read policy: %w", err)
	}
	e.mu.RLock()
	held, memory := e.etag, e.policy.Version
	e.mu.RUnlock()
	base, expected := l.policy.Version, l.policy.Version
	switch {
	case l.invalid != nil:
		// A stored document that cannot be used is repaired from the version held in memory.
		expected = memory
		base = max(base, expected)
	case l.etag != held:
		e.adopt(l)
		return Policy{}, fmt.Errorf("%w: the stored policy is not the one this edit started from", ErrConflict)
	}
	if next.Version != expected {
		e.adopt(l)
		return Policy{}, fmt.Errorf("%w: it is at version %d, the edit started from %d", ErrConflict, expected, next.Version)
	}
	cond := store.Condition{IfNoneMatch: true}
	if l.exists {
		if l.etag == "" {
			return Policy{}, errors.New("access: the stored policy has no ETag to write against")
		}
		cond = store.Condition{IfMatch: l.etag}
	}
	next = next.clone()
	next.Version = base + 1
	next.UpdatedAt = time.Now().UTC()
	next.UpdatedBy = by.ID
	tag, err := store.PutJSON(ctx, e.backend, PolicyKey, next, cond)
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		return Policy{}, fmt.Errorf("%w: %w", ErrConflict, err)
	}
	if err != nil {
		return Policy{}, fmt.Errorf("access: write policy: %w", err)
	}
	e.mu.Lock()
	e.policy, e.etag, e.seen = next, tag, "ok:"+tag
	e.mu.Unlock()
	e.cache.dropPrincipals()
	logger.Info("policy saved", policyVersionAttr(next.Version), logs.PrincipalAttr(by.ID))
	e.opts.Audit.Record(Entry{
		Kind:      AuditPolicy,
		Principal: by.ID,
		Allowed:   true,
		Detail:    fmt.Sprintf("policy version %d replaced by version %d", base, next.Version),
	})
	return next.clone(), nil
}

// RegisterDeriver installs the derived check for one integration; nil removes it.
func (e *Engine) RegisterDeriver(integration string, d Deriver) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if d == nil {
		delete(e.derivers, integration)
		return
	}
	e.derivers[integration] = d
}

func (e *Engine) deriver(integration string) Deriver {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.derivers[integration]
}

// Principal resolves a Slack user; External marks bots, guests, strangers and deactivated users.
func (e *Engine) Principal(ctx context.Context, slackID string) (Principal, error) {
	entry, err := e.resolve(ctx, slackID)
	if err != nil {
		return Principal{}, err
	}
	return e.withGroups(ctx, entry.principal), nil
}

// PrincipalByEmail resolves the workspace member who owns the address.
func (e *Engine) PrincipalByEmail(ctx context.Context, email string) (Principal, error) {
	if e == nil || e.dir == nil {
		return Principal{}, errNoDirectory
	}
	addr := normalEmail(email)
	if addr == "" {
		return Principal{}, errNoSuchUser
	}
	id, ok, renew := e.cache.email(addr, time.Now())
	if renew {
		e.renew(func(ctx context.Context) { e.lookUpEmail(ctx, addr, true) })
	}
	if ok {
		if id == "" {
			return Principal{}, errNoSuchUser
		}
		p, err := e.Principal(ctx, id)
		if err != nil {
			return Principal{}, err
		}
		if p.Email == addr {
			return p, nil
		}
		e.cache.dropEmail(addr)
	}
	found, err := shared(ctx, e, "email:"+addr, func(ctx context.Context) principalEntry { return e.lookUpEmail(ctx, addr, false) })
	if err != nil {
		return Principal{}, err
	}
	if found.err != nil {
		return Principal{}, found.err
	}
	return e.withGroups(ctx, found.principal), nil
}

func (e *Engine) lookUpEmail(ctx context.Context, addr string, renewal bool) principalEntry {
	gen, now := e.cache.gen(), time.Now()
	who, err := e.dir.UserByEmail(ctx, addr)
	switch {
	case err != nil:
		err = fmt.Errorf("access: look up by email: %w", err)
	case who.ID == "" || unattendedID(who.ID):
		err = errNoSuchUser
	case normalEmail(who.Email) != addr:
		err = errNoSuchUser
	}
	if err != nil {
		if !renewal {
			e.cache.putEmail(gen, addr, failedSlot("", now), now)
		}
		return principalEntry{err: err}
	}
	e.cache.putEmail(gen, addr, liveSlot(who.ID, now, e.opts.PrincipalTTL), now)
	if hit, ok, renew := e.cache.principal(who.ID, now); ok && hit.err == nil && hit.principal.Email == addr {
		if renew {
			e.renewPrincipal(who.ID)
		}
		return hit
	}
	entry := entryOf(who.ID, who)
	e.cache.putPrincipal(gen, who.ID, liveSlot(entry, now, e.opts.PrincipalTTL), now)
	return entry
}

func (e *Engine) resolve(ctx context.Context, id string) (principalEntry, error) {
	if e == nil || e.dir == nil {
		return principalEntry{}, errNoDirectory
	}
	if id == "" || unattendedID(id) {
		return principalEntry{}, errNotPerson
	}
	hit, ok, renew := e.cache.principal(id, time.Now())
	if renew {
		e.renewPrincipal(id)
	}
	if !ok {
		var err error
		if hit, err = shared(ctx, e, "user:"+id, func(ctx context.Context) principalEntry { return e.lookUpPrincipal(ctx, id, false) }); err != nil {
			return principalEntry{}, err
		}
	}
	return hit, hit.err
}

func (e *Engine) renewPrincipal(id string) {
	e.renew(func(ctx context.Context) { e.lookUpPrincipal(ctx, id, true) })
}

func (e *Engine) lookUpPrincipal(ctx context.Context, id string, renewal bool) principalEntry {
	gen, now := e.cache.gen(), time.Now()
	who, err := e.dir.User(ctx, id)
	if err == nil && who.ID != id {
		err = fmt.Errorf("the directory answered with %q", who.ID)
	}
	if err != nil {
		entry := principalEntry{err: fmt.Errorf("access: look up %s: %w", id, err)}
		if !renewal {
			e.cache.putPrincipal(gen, id, failedSlot(entry, now), now)
		}
		return entry
	}
	entry := entryOf(id, who)
	e.cache.putPrincipal(gen, id, liveSlot(entry, now, e.opts.PrincipalTTL), now)
	return entry
}

func entryOf(id string, who Identity) principalEntry {
	return principalEntry{deleted: who.Deleted, principal: Principal{
		Kind:     Person,
		ID:       id,
		Email:    normalEmail(who.Email),
		Name:     who.Name,
		External: who.Bot || who.Guest || who.Stranger || who.Deleted,
	}}
}

func (e *Engine) withGroups(ctx context.Context, p Principal) Principal {
	if !p.External {
		// Not cached with the profile: that would add the profile's lifetime to theirs.
		p.Groups = e.groupsOf(ctx, p.ID)
	}
	return p
}

func (e *Engine) groupsOf(ctx context.Context, user string) []string {
	groups := e.snapshot().groups(e.opts.BootstrapAdmins)
	in := make([]bool, len(groups))
	var g errgroup.Group
	g.SetLimit(maxParallelLookups)
	for i, group := range groups {
		g.Go(func() error {
			in[i] = e.member(ctx, inGroup, group, user)
			return nil
		})
	}
	_ = g.Wait()
	var out []string
	for i, group := range groups {
		if in[i] {
			out = append(out, group)
		}
	}
	return out
}

func normalEmail(raw string) string {
	addr := asciiLower(strings.TrimSpace(raw))
	if !validEmail(addr) {
		return ""
	}
	return addr
}

func (e *Engine) current(ctx context.Context, p Principal) (Principal, error) {
	if p.Kind != Person {
		return Principal{}, errNotPerson
	}
	// Only the id is taken from p: a stored or hand-built principal must not carry stale groups, email or status.
	entry, err := e.resolve(ctx, p.ID)
	if err != nil {
		return Principal{}, err
	}
	if entry.deleted {
		return Principal{}, errDeactivated
	}
	return entry.principal, nil
}

// InChannel reports whether p is in the Slack channel, from the membership cache the policy checks use.
func (e *Engine) InChannel(ctx context.Context, p Principal, channel string) bool {
	return p.Kind == Person && e.member(ctx, inChannel, channel, p.ID)
}

func (e *Engine) member(ctx context.Context, kind memberKind, container, user string) bool {
	if e.dir == nil || container == "" || user == "" {
		return false
	}
	key := memberKey{kind: kind, container: container, user: user}
	in, ok, renew := e.cache.member(key, time.Now())
	if renew {
		e.renew(func(ctx context.Context) { e.lookUpMember(ctx, key, true) })
	}
	if ok {
		return in
	}
	in, err := shared(ctx, e, key.flight(), func(ctx context.Context) bool { return e.lookUpMember(ctx, key, false) })
	return err == nil && in
}

func (e *Engine) lookUpMember(ctx context.Context, key memberKey, renewal bool) bool {
	gen, now := e.cache.gen(), time.Now()
	var in bool
	var err error
	if key.kind == inGroup {
		in, err = e.dir.InGroup(ctx, key.user, key.container)
	} else {
		in, err = e.dir.InChannel(ctx, key.user, key.container)
	}
	if err != nil {
		logger.Warn("a membership could not be read", logs.UserAttr(key.user), memberOfAttr(key.container), logs.ErrAttr(err))
		if !renewal {
			e.cache.putMember(gen, key, failedSlot(false, now), now)
		}
		return false
	}
	e.cache.putMember(gen, key, liveSlot(in, now, e.opts.MembershipTTL), now)
	return in
}

func emailDomain(addr string) string {
	_, domain, _ := strings.Cut(addr, "@")
	return domain
}

func (e *Engine) matches(ctx context.Context, p Principal, subjects []string) bool {
	var groups []string
	for _, s := range subjects {
		if s == SubjectAll {
			if !p.External {
				return true
			}
			continue
		}
		kind, value, _ := strings.Cut(s, ":")
		switch kind + ":" {
		case userPrefix:
			if value == p.ID {
				return true
			}
		case emailPrefix:
			if p.Email != "" && asciiLower(value) == p.Email {
				return true
			}
		case domainPrefix:
			if !p.External && p.Email != "" && asciiLower(value) == emailDomain(p.Email) {
				return true
			}
		case groupPrefix:
			groups = append(groups, value)
		}
	}
	if p.External {
		return false
	}
	for _, g := range groups {
		if e.member(ctx, inGroup, g, p.ID) {
			return true
		}
	}
	return false
}

func deny(format string, args ...any) Decision {
	return Decision{Reason: fmt.Sprintf(format, args...)}
}

func label(integration string) string {
	if id, ok := strings.CutPrefix(integration, "mcp:"); ok {
		return "The " + id + " connector"
	}
	r := []rune(integration)
	if len(r) == 0 {
		return "This integration"
	}
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

func useDenial() Decision {
	return deny("You are not enabled to use this assistant; ask an access admin.")
}

func identityDenial(err error) Decision {
	switch {
	case errors.Is(err, errDeactivated):
		return deny("Your Slack account is deactivated, so nothing is allowed.")
	case errors.Is(err, errNotPerson):
		return deny("No identity came with this request, so it was denied.")
	}
	return deny("Your Slack account could not be verified just now; try again in a minute.")
}

func serviceRule(pol Policy, p Principal) (string, ServiceRule, bool) {
	name, ok := strings.CutPrefix(p.ID, ServicePrefix)
	if !ok || p.Kind != Service {
		return name, ServiceRule{}, false
	}
	rule, ok := pol.Services[name]
	return name, rule, ok
}

// Service returns the principal of a service the policy names.
func (e *Engine) Service(name string) (Principal, bool) {
	if e == nil || name == "" {
		return Principal{}, false
	}
	if _, ok := e.snapshot().Services[name]; !ok {
		return Principal{}, false
	}
	return Principal{Kind: Service, ID: ServicePrefix + name, Name: name}, true
}

// MayUse reports whether the principal may start a run at all.
func (e *Engine) MayUse(ctx context.Context, p Principal) Decision {
	if e == nil || p.IsZero() {
		return identityDenial(errNotPerson)
	}
	pol := e.snapshot()
	if p.Kind == Service {
		name, _, ok := serviceRule(pol, p)
		if !ok {
			return deny("The service %q is not declared in the access policy.", name)
		}
		return Decision{Allow: true}
	}
	if p.Kind == Key {
		if _, ok := e.enabledKey(p); !ok {
			return keyDenial()
		}
		return Decision{Allow: true}
	}
	cur, err := e.current(ctx, p)
	if err != nil {
		return identityDenial(err)
	}
	if !e.matches(ctx, cur, pol.Use) {
		return useDenial()
	}
	return Decision{Allow: true}
}

func authorizeService(pol Policy, p Principal, r Request) Decision {
	name, rule, ok := serviceRule(pol, p)
	if !ok {
		return deny("The service %q is not declared in the access policy.", name)
	}
	if !slices.Contains(rule.Write, r.Integration) && (r.Action != Read || !slices.Contains(rule.Read, r.Integration)) {
		return deny("The service %q does not declare %s access to %s; add it to the service's capabilities.", name, r.Action, r.Integration)
	}
	if offChannel(rule.Channels, r) {
		return deny("The service %q may write only to the Slack channels its rule lists; name one of them, or add the channel to the service in the access policy.", name)
	}
	return Decision{Allow: true}
}

func offChannel(channels []string, r Request) bool {
	return r.Integration == slackChannels && r.Action == Write && len(channels) > 0 && !slices.Contains(channels, r.Resource[ResourceChannel])
}

func ruleSubjects(rule Rule, a Action) []string {
	if a == Write {
		return rule.Write
	}
	return append(slices.Clone(rule.Read), rule.Write...)
}

func guardrailDenial(p Principal, r Request, listed, readable bool) Decision {
	name := label(r.Integration)
	switch {
	case !listed:
		return deny("%s is not enabled in the access policy; ask an access admin.", name)
	case p.External:
		return deny("%s is not enabled for guests, bots or people outside the workspace; ask an access admin to add you by name.", name)
	case r.Action == Write && readable:
		return deny("You have read-only access to %s; ask an access admin for write access.", name)
	}
	return deny("%s is not enabled for your groups; ask an access admin.", name)
}

// Authorize answers one access question and denies what it cannot verify; a service or an API key never needs confirmation, as nobody is present to answer and its permissions were reviewed when saved.
func (e *Engine) Authorize(ctx context.Context, p Principal, r Request) Decision {
	if e == nil || p.IsZero() {
		return identityDenial(errNotPerson)
	}
	if r.Integration == "" || (r.Action != Read && r.Action != Write) {
		return deny("The request names no integration or no valid action, so it was denied.")
	}
	pol := e.snapshot()
	if p.Kind == Service {
		return authorizeService(pol, p, r)
	}
	if p.Kind == Key {
		k, ok := e.enabledKey(p)
		if !ok {
			return keyDenial()
		}
		return authorizeKey(k, r)
	}
	cur, err := e.current(ctx, p)
	if err != nil {
		return identityDenial(err)
	}
	if !e.matches(ctx, cur, pol.Use) {
		return useDenial()
	}
	mode := pol.Derived[r.Integration]
	rule, listed := pol.Integrations[r.Integration]
	if !listed || !e.matches(ctx, cur, ruleSubjects(rule, r.Action)) {
		if mode == DerivedShadow {
			e.shadow(ctx, cur, r, false)
		}
		readable := listed && r.Action == Write && e.matches(ctx, cur, ruleSubjects(rule, Read))
		return guardrailDenial(cur, r, listed, readable)
	}
	if channel := r.Resource[ResourceChannel]; r.Integration == slackChannels && channel != "" {
		if !e.member(ctx, inChannel, channel, cur.ID) {
			return deny("You are not a member of that Slack channel; join it or ask to be invited, then try again.")
		}
	}
	switch mode {
	case "", DerivedOff:
	case DerivedShadow:
		e.shadow(ctx, cur, r, true)
	case DerivedEnforce:
		if d := e.enforce(ctx, cur, r); !d.Allow {
			return d
		}
	default:
		return deny("%s has an unknown access mode in the policy; ask an access admin.", label(r.Integration))
	}
	return Decision{Allow: true, Confirm: r.Action == Write && r.Tool != "" && slices.Contains(pol.Confirm, r.Tool)}
}

func (e *Engine) enforce(ctx context.Context, p Principal, r Request) Decision {
	name := label(r.Integration)
	d := e.deriver(r.Integration)
	if d == nil {
		return deny("Your own access in %s cannot be checked yet; ask an access admin.", name)
	}
	allow, err := d.Check(ctx, p, r)
	if err != nil {
		logger.Warn("a derived access check failed", logs.PrincipalAttr(p.ID), logs.IntegrationAttr(r.Integration), logs.ErrAttr(err))
		return deny("Your own access in %s could not be verified just now; try again in a minute.", name)
	}
	if !allow {
		return deny("%s does not show you holding this access yourself; ask its owner to grant it to your account.", name)
	}
	return Decision{Allow: true}
}

func (e *Engine) shadow(ctx context.Context, p Principal, r Request, guardrail bool) {
	d := e.deriver(r.Integration)
	if d == nil || e.opts.OnShadow == nil {
		return
	}
	derived, err := d.Check(ctx, p, r)
	if err != nil {
		logger.Warn("a shadow access check failed", logs.PrincipalAttr(p.ID), logs.IntegrationAttr(r.Integration), logs.ErrAttr(err))
		derived = false
	}
	if derived != guardrail {
		e.opts.OnShadow(p, r, guardrail, derived)
	}
}

// Grant lists what the guardrail allows the principal right now, nothing for a person outside Use; derived and channel checks stay per call.
func (e *Engine) Grant(ctx context.Context, p Principal) Grant {
	if e == nil || p.IsZero() {
		return Grant{}
	}
	pol := e.snapshot()
	if p.Kind == Service {
		_, rule, ok := serviceRule(pol, p)
		if !ok {
			return Grant{}
		}
		return NewGrant(rule.Read, rule.Write)
	}
	if p.Kind == Key {
		k, ok := e.enabledKey(p)
		if !ok {
			return Grant{}
		}
		return NewGrant(k.Permissions.Integrations.Read, k.Permissions.Integrations.Write)
	}
	cur, err := e.current(ctx, p)
	if err != nil || !e.matches(ctx, cur, pol.Use) {
		return Grant{}
	}
	var read, write []string
	for id, rule := range pol.Integrations {
		switch {
		case e.matches(ctx, cur, rule.Write):
			write = append(write, id)
		case e.matches(ctx, cur, rule.Read):
			read = append(read, id)
		}
	}
	return NewGrant(read, write)
}

// MayTrigger reports whether the person may use the assistant and start the named service, or the API key lists it.
func (e *Engine) MayTrigger(ctx context.Context, p Principal, service string) bool {
	if e == nil || p.IsZero() {
		return false
	}
	pol := e.snapshot()
	rule, ok := pol.Services[service]
	if !ok {
		return false
	}
	if p.Kind == Key {
		return slices.Contains(e.keyStartable(pol, p), service)
	}
	cur, err := e.current(ctx, p)
	if err != nil {
		return false
	}
	return e.matches(ctx, cur, pol.Use) && e.matches(ctx, cur, rule.Trigger)
}

// Startable lists the services whose work the principal may start, sorted.
func (e *Engine) Startable(ctx context.Context, p Principal) []string {
	if e == nil || p.IsZero() {
		return nil
	}
	pol := e.snapshot()
	if p.Kind == Key {
		return e.keyStartable(pol, p)
	}
	cur, err := e.current(ctx, p)
	if err != nil || !e.matches(ctx, cur, pol.Use) {
		return nil
	}
	var out []string
	for name, rule := range pol.Services {
		if e.matches(ctx, cur, rule.Trigger) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// HasRole reports whether the person holds the role, whether or not they may use the assistant; access admins hold every role. An API key holds the roles its permission set stands for.
func (e *Engine) HasRole(ctx context.Context, p Principal, role string) bool {
	if e == nil || p.IsZero() || !slices.Contains(roleNames, role) {
		return false
	}
	if p.Kind == Key {
		k, ok := e.enabledKey(p)
		return ok && slices.Contains(k.Permissions.Roles(), role)
	}
	cur, err := e.current(ctx, p)
	if err != nil {
		return false
	}
	if e.matches(ctx, cur, e.opts.BootstrapAdmins) {
		return true
	}
	if role == RoleAccessAdmin {
		return false
	}
	return e.matches(ctx, cur, e.snapshot().Roles[role])
}
