// Package skills manages the on-demand instruction blocks a session may load.
// Built-in skills ship with the binary and are read-only; stored skills are
// created from the console or synced from git, kept under Prefix in the state
// bucket, and offered to the audience they name.
package skills

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/store"
)

//go:embed builtin/*/SKILL.md
var builtinFiles embed.FS

const builtinDir = "builtin"

// Prefix is the object prefix stored skills are kept under.
const Prefix = "skills/"

const (
	KindBuiltin = "builtin"
	KindCustom  = "custom"

	maxNameLen         = 80
	maxDescriptionLen  = 240
	maxInstructionsLen = 16 << 10
)

// Skill is one instruction block. Audience lists the access-policy subjects it is offered to; empty means everyone.
type Skill struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Instructions string   `json:"instructions"`
	Audience     []string `json:"audience,omitempty"`
	Integrations []string `json:"integrations,omitempty"`
	Enabled      bool     `json:"enabled"`
	Paused       bool     `json:"paused,omitempty"` // a person disabled it; a sync from git keeps it disabled
	Kind         string   `json:"kind"`
	Source       string   `json:"source,omitempty"`     // "ui", "gitops" when a descriptor in git declares the skill, or the file of a built-in one
	SourceRef    string   `json:"source_ref,omitempty"` // the descriptor of a "gitops" skill, as owner/repo@branch:path
	CreatedBy    string   `json:"created_by,omitempty"`
	CreatedAt    string   `json:"created_at,omitempty"`
	UpdatedAt    string   `json:"updated_at,omitempty"`
}

func (s *Skill) managed() bool { return s.Source == "gitops" }

// Patch carries the fields a PATCH request may change; nil means unchanged.
type Patch struct {
	Name         *string   `json:"name"`
	Description  *string   `json:"description"`
	Instructions *string   `json:"instructions"`
	Audience     *[]string `json:"audience"`
	Integrations *[]string `json:"integrations"`
	Enabled      *bool     `json:"enabled"`
}

func (p Patch) onlyEnabled() bool {
	return p.Enabled != nil && p == Patch{Enabled: p.Enabled}
}

// Entry is one skill as the harness planner and compiler see it.
type Entry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Integrations []string `json:"integrations,omitempty"`
	Audience     []string `json:"audience,omitempty"`
	Builtin      bool     `json:"builtin"`
	Body         string   `json:"body"`
}

var (
	ErrNotFound  = errors.New("skill not found")
	ErrReadOnly  = errors.New("built-in skills ship with the application and cannot be changed here")
	ErrForbidden = errors.New("changing skills is restricted to the role that manages them")

	errManagedEdit   = errors.New("skill is managed via GitOps and cannot be edited from the UI; edit the file in the source repo instead")
	errManagedDelete = errors.New("skill is managed via GitOps and cannot be deleted from the UI; remove the file from the source repo instead")
)

// Registry serves the built-in skills and the stored ones from the state bucket.
type Registry struct {
	docs *store.Documents[Skill]

	mu        sync.RWMutex
	authorize func(*http.Request) bool
}

// SetAuthorizer installs the check a request must pass to add, change or delete a skill; reads stay open to every console user.
func (r *Registry) SetAuthorizer(fn func(*http.Request) bool) {
	r.mu.Lock()
	r.authorize = fn
	r.mu.Unlock()
}

func (r *Registry) authorized(req *http.Request) bool {
	r.mu.RLock()
	fn := r.authorize
	r.mu.RUnlock()
	return fn == nil || fn(req)
}

// New loads the skills stored under Prefix.
func New(ctx context.Context, b *store.Backend) (*Registry, error) {
	r := &Registry{
		docs: store.NewDocuments(b, Prefix, store.FlatKeyRe, func(s *Skill) error {
			switch {
			case s.ID == "" || !store.IDRe.MatchString(s.ID):
				return errors.New("missing or invalid id")
			case isBuiltin(s.ID):
				return errors.New("id belongs to a built-in skill")
			}
			return nil
		}),
	}
	if err := r.docs.Load(ctx); err != nil {
		return nil, fmt.Errorf("load skills: %w", err)
	}
	return r, nil
}

// StartRefresh picks up skills written by other replicas every interval.
func (r *Registry) StartRefresh(ctx context.Context, interval time.Duration) {
	r.docs.StartRefresh(ctx, interval, nil)
}

// Count is the number of stored skills.
func (r *Registry) Count() int { return r.docs.Len() }

func docKey(id string) string { return id + ".json" }

func isBuiltin(id string) bool {
	return slices.ContainsFunc(builtinEntries(), func(e Entry) bool { return e.ID == id })
}

func builtinSkills() []Skill {
	entries := builtinEntries()
	out := make([]Skill, 0, len(entries))
	for _, e := range entries {
		out = append(out, Skill{
			ID: e.ID, Name: e.Name, Description: e.Description, Instructions: e.Body,
			Integrations: slices.Clone(e.Integrations), Enabled: true, Kind: KindBuiltin,
			Source: "skills/" + builtinDir + "/" + e.ID + "/SKILL.md",
		})
	}
	return out
}

func byName(list []*Skill) {
	sort.Slice(list, func(i, j int) bool {
		if a, b := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name); a != b {
			return a < b
		}
		return list[i].ID < list[j].ID
	})
}

// List returns the built-in skills sorted by id, then the stored ones sorted by name.
func (r *Registry) List() []Skill {
	out := builtinSkills()
	var stored []*Skill
	r.docs.Range(func(_ string, s *Skill) {
		s.Kind = KindCustom
		stored = append(stored, s)
	})
	byName(stored)
	for _, s := range stored {
		out = append(out, *s)
	}
	return out
}

// Get returns a stored skill by ID.
func (r *Registry) Get(id string) (*Skill, bool) {
	s, ok := r.docs.Get(docKey(id))
	if !ok {
		return nil, false
	}
	s.Kind = KindCustom
	return s, true
}

func (r *Registry) find(ctx context.Context, id string) (*Skill, error) {
	if s, ok := r.Get(id); ok {
		return s, nil
	}
	// Another replica may have stored it since the cache was last refreshed.
	s, err := r.docs.Reload(ctx, docKey(id))
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("read skill %s: %w", id, err)
	}
	s.Kind = KindCustom
	return s, nil
}

// Create validates and stores a new skill; the ID, kind and timestamps of in are ignored.
func (r *Registry) Create(ctx context.Context, in Skill) (*Skill, error) {
	s := Skill{
		Name:         in.Name,
		Description:  in.Description,
		Instructions: in.Instructions,
		Audience:     in.Audience,
		Integrations: in.Integrations,
		Enabled:      in.Enabled,
		Kind:         KindCustom,
		Source:       "ui",
		CreatedBy:    strings.TrimSpace(in.CreatedBy),
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.normalize(); err != nil {
		return nil, err
	}
	id, err := store.NewID()
	if err != nil {
		return nil, err
	}
	s.ID = id
	if err := r.docs.Create(ctx, docKey(id), &s); err != nil {
		return nil, err
	}
	cp := s
	return &cp, nil
}

// Update applies a partial change to a stored skill; one that comes from git takes only Enabled.
func (r *Registry) Update(ctx context.Context, id string, p Patch) (*Skill, error) {
	if isBuiltin(id) {
		return nil, ErrReadOnly
	}
	s, err := r.docs.Update(ctx, docKey(id), func(s *Skill) error {
		if s.managed() && !p.onlyEnabled() {
			return errManagedEdit
		}
		s.Kind = KindCustom
		if p.Name != nil {
			s.Name = *p.Name
		}
		if p.Description != nil {
			s.Description = *p.Description
		}
		if p.Instructions != nil {
			s.Instructions = *p.Instructions
		}
		if p.Audience != nil {
			s.Audience = *p.Audience
		}
		if p.Integrations != nil {
			s.Integrations = *p.Integrations
		}
		if p.Enabled != nil {
			s.Enabled, s.Paused = *p.Enabled, !*p.Enabled
		}
		if err := s.normalize(); err != nil {
			return err
		}
		s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	return s, err
}

// Delete removes a stored skill.
func (r *Registry) Delete(ctx context.Context, id string) error {
	if isBuiltin(id) {
		return ErrReadOnly
	}
	if _, ok := r.docs.Get(docKey(id)); !ok {
		return ErrNotFound
	}
	if err := r.docs.Delete(ctx, docKey(id)); err != nil {
		return fmt.Errorf("delete skill: %w", err)
	}
	return nil
}

func (r *Registry) remove(ctx context.Context, id string) error {
	if isBuiltin(id) {
		return ErrReadOnly
	}
	s, err := r.find(ctx, id)
	if err != nil {
		return err
	}
	if s.managed() {
		return errManagedDelete
	}
	return r.Delete(ctx, id)
}

func block(s *Skill) string {
	return fmt.Sprintf("Skill — %s:\n%s", s.Name, s.Instructions)
}

// ProjectInstructions returns the blocks of the enabled stored skills a project names, then those of every enabled stored skill open to everyone.
func (r *Registry) ProjectInstructions(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if s, ok := r.docs.Get(docKey(id)); ok && s.Enabled {
			out = append(out, block(s))
		}
	}
	var open []*Skill
	r.docs.Range(func(_ string, s *Skill) {
		if s.Enabled && len(s.Audience) == 0 && !slices.Contains(ids, s.ID) {
			open = append(open, s)
		}
	})
	byName(open)
	for _, s := range open {
		out = append(out, block(s))
	}
	return out
}

func (s *Skill) normalize() error {
	s.Name = strings.TrimSpace(s.Name)
	s.Description = strings.TrimSpace(s.Description)
	s.Instructions = strings.TrimSpace(s.Instructions)
	s.Audience = normalizeSubjects(s.Audience)
	s.Integrations = normalizeSet(s.Integrations)
	switch {
	case s.Name == "":
		return errors.New("name is required")
	case len(s.Name) > maxNameLen:
		return fmt.Errorf("name must be at most %d characters", maxNameLen)
	case len(s.Description) > maxDescriptionLen:
		return fmt.Errorf("description must be at most %d characters", maxDescriptionLen)
	case s.Instructions == "":
		return errors.New("instructions are required")
	case len(s.Instructions) > maxInstructionsLen:
		return fmt.Errorf("instructions must be at most %d characters", maxInstructionsLen)
	}
	return checkTargets(s.Audience, s.Integrations)
}

func normalizeSet(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func normalizeSubjects(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		kind, value, ok := strings.Cut(strings.TrimSpace(v), ":")
		// A session matches an audience by exact string against lower-cased addresses, so a mixed-case one would never match.
		if ok && (kind == "email" || kind == "domain") {
			v = kind + ":" + asciiLower(value)
		}
		out = append(out, v)
	}
	return normalizeSet(out)
}

func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

func checkTargets(audience, integrations []string) error {
	// The access package exports its subject and integration grammar only through Validate.
	for _, a := range audience {
		if access.Validate(access.Policy{Use: []string{a}}) != nil {
			return fmt.Errorf("audience: %q is not a subject (use *, group:<id>, user:<id>, email:<address> or domain:<domain>)", a)
		}
	}
	for _, i := range integrations {
		if access.Validate(access.Policy{Integrations: map[string]access.Rule{i: {}}}) != nil {
			return fmt.Errorf("integrations: %q is not an integration id", i)
		}
	}
	return nil
}

type frontMatter struct {
	Name         string   `yaml:"name"`
	Description  string   `yaml:"description"`
	Integrations []string `yaml:"integrations"`
}

var builtinEntries = sync.OnceValue(func() []Entry {
	paths, err := fs.Glob(builtinFiles, builtinDir+"/*/SKILL.md")
	if err != nil {
		panic(fmt.Sprintf("skills: list built-in skills: %v", err))
	}
	out := make([]Entry, 0, len(paths))
	for _, p := range paths {
		raw, err := builtinFiles.ReadFile(p)
		if err != nil {
			panic(fmt.Sprintf("skills: read %s: %v", p, err))
		}
		e, err := parseBuiltin(path.Base(path.Dir(p)), raw)
		if err != nil {
			panic(fmt.Sprintf("skills: %s: %v", p, err))
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
})

func parseBuiltin(id string, raw []byte) (Entry, error) {
	rest, found := bytes.CutPrefix(bytes.TrimSpace(raw), []byte("---\n"))
	head, body, closed := bytes.Cut(rest, []byte("\n---\n"))
	if !found || !closed {
		return Entry{}, errors.New("missing front matter")
	}
	var fm frontMatter
	if err := yaml.Load(head, &fm, yaml.WithKnownFields()); err != nil {
		return Entry{}, fmt.Errorf("front matter: %w", err)
	}
	e := Entry{
		ID:           id,
		Name:         Humanize(id),
		Description:  strings.TrimSpace(fm.Description),
		Integrations: normalizeSet(fm.Integrations),
		Builtin:      true,
		Body:         strings.TrimSpace(string(body)),
	}
	switch {
	case !store.IDRe.MatchString(id):
		return Entry{}, errors.New("directory name is not a skill id")
	case fm.Name != id:
		return Entry{}, fmt.Errorf("name %q must equal the directory name", fm.Name)
	case e.Description == "":
		return Entry{}, errors.New("description is required")
	case len(e.Description) > maxDescriptionLen:
		return Entry{}, fmt.Errorf("description must be at most %d characters", maxDescriptionLen)
	case e.Body == "":
		return Entry{}, errors.New("empty body")
	}
	if err := checkTargets(nil, e.Integrations); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// Builtin returns the skills shipped with the binary, sorted by id.
func Builtin() []Entry {
	return slices.Clone(builtinEntries())
}

// Catalog returns the built-in skills followed by every enabled stored skill.
func (r *Registry) Catalog() []Entry {
	var stored []Entry
	r.docs.Range(func(_ string, s *Skill) {
		if !s.Enabled {
			return
		}
		stored = append(stored, Entry{
			ID:           s.ID,
			Name:         s.Name,
			Description:  s.Description,
			Integrations: slices.Clone(s.Integrations),
			Audience:     slices.Clone(s.Audience),
			Body:         s.Instructions,
		})
	})
	sort.Slice(stored, func(i, j int) bool {
		if a, b := strings.ToLower(stored[i].Name), strings.ToLower(stored[j].Name); a != b {
			return a < b
		}
		return stored[i].ID < stored[j].ID
	})
	return append(Builtin(), stored...)
}

// Humanize turns a prompt key like "slack_formatting" into "Slack formatting".
func Humanize(key string) string {
	words := strings.Fields(strings.ReplaceAll(strings.ReplaceAll(key, "_", " "), "-", " "))
	if len(words) == 0 {
		return key
	}
	words[0] = strings.ToUpper(words[0][:1]) + words[0][1:]
	return strings.Join(words, " ")
}

type createRequest struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Instructions string   `json:"instructions"`
	Audience     []string `json:"audience"`
	Integrations []string `json:"integrations"`
	Enabled      bool     `json:"enabled"`
}

// RegisterRoutes mounts the skills API; every verb but GET goes through the authorizer, and userFor may be nil.
//
//	GET    /api/skills          → list (built-in, then stored)
//	POST   /api/skills          → create a stored skill
//	GET    /api/skills/{id}     → one skill
//	PATCH  /api/skills/{id}     → partial update
//	DELETE /api/skills/{id}     → delete
func (r *Registry) RegisterRoutes(apiMux httpx.Router, userFor func(*http.Request) string) {
	apiMux.HandleFunc("/api/skills", func(w http.ResponseWriter, req *http.Request) {
		if err := httpx.CheckSameOrigin(req); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		switch req.Method {
		case http.MethodGet:
			httpx.WriteJSON(w, http.StatusOK, r.List())
		case http.MethodPost:
			if !r.authorized(req) {
				http.Error(w, ErrForbidden.Error(), http.StatusForbidden)
				return
			}
			var in createRequest
			if err := decodeBody(req, &in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			draft := Skill{
				Name: in.Name, Description: in.Description, Instructions: in.Instructions,
				Audience: in.Audience, Integrations: in.Integrations, Enabled: in.Enabled,
			}
			if userFor != nil {
				draft.CreatedBy = userFor(req)
			}
			s, err := r.Create(req.Context(), draft)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			httpx.WriteJSON(w, http.StatusCreated, s)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	apiMux.HandleFunc("/api/skills/{id}", func(w http.ResponseWriter, req *http.Request) {
		if err := httpx.CheckSameOrigin(req); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		id := req.PathValue("id")
		if req.Method != http.MethodGet && !r.authorized(req) {
			http.Error(w, ErrForbidden.Error(), http.StatusForbidden)
			return
		}
		switch req.Method {
		case http.MethodGet:
			if i := slices.IndexFunc(builtinEntries(), func(e Entry) bool { return e.ID == id }); i >= 0 {
				httpx.WriteJSON(w, http.StatusOK, builtinSkills()[i])
				return
			}
			s, err := r.find(req.Context(), id)
			if err != nil {
				http.Error(w, err.Error(), statusFor(err, http.StatusInternalServerError))
				return
			}
			httpx.WriteJSON(w, http.StatusOK, s)
		case http.MethodPatch, http.MethodPut:
			var p Patch
			if err := decodeBody(req, &p); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			s, err := r.Update(req.Context(), id, p)
			if err != nil {
				http.Error(w, err.Error(), statusFor(err, http.StatusBadRequest))
				return
			}
			httpx.WriteJSON(w, http.StatusOK, s)
		case http.MethodDelete:
			if err := r.remove(req.Context(), id); err != nil {
				http.Error(w, err.Error(), statusFor(err, http.StatusInternalServerError))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}

func statusFor(err error, otherwise int) int {
	switch {
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrReadOnly), errors.Is(err, errManagedEdit), errors.Is(err, errManagedDelete):
		return http.StatusForbidden
	default:
		return otherwise
	}
}

func decodeBody(req *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(req.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}
