// Package kuberun runs each session as a Kubernetes Job with its token in a Secret the Job owns.
package kuberun

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/sessions"
)

const (
	jobPrefix         = "arbetern-session-"
	idPrefix          = "arb_"
	tokenPlaceholder  = "arbetern-session-token"
	tokenKey          = "token"
	sessionContainer  = "session"
	gatewayEnv        = "ARBETERN_GATEWAY_URL"
	hashLabel         = "arbetern.io/session-hash"
	kindLabel         = "arbetern.io/kind"
	sizeLabel         = "arbetern.io/size"
	sessionAnnotation = "arbetern.io/session"
	templateTTL       = time.Minute
	defaultGrace      = 10 * time.Minute
	minDeadline       = time.Minute
	kubeTimeout       = 20 * time.Second
)

// Config is what the runner needs to run sessions as Jobs.
type Config struct {
	Kube          *kube.Client
	Namespace     string
	Templates     map[sessions.Size]string // file holding the Job template for each pod size, as JSON; a size without one uses the light template
	GatewayURL    string                   // the gateway as session pods reach it
	DeadlineGrace time.Duration            // added to the session's remaining lifetime; 10 minutes when zero
}

// Runner is a sessions.Runner backed by Jobs in one namespace.
type Runner struct {
	cfg       Config
	templates *ttlcache.Keyed[string, []byte]
	now       func() time.Time
}

var _ sessions.Runner = (*Runner)(nil)

// New validates cfg and every template it names.
func New(cfg Config) (*Runner, error) {
	cfg.Namespace, cfg.GatewayURL = strings.TrimSpace(cfg.Namespace), strings.TrimSpace(cfg.GatewayURL)
	cfg.Templates = maps.Clone(cfg.Templates)
	maps.DeleteFunc(cfg.Templates, func(_ sessions.Size, file string) bool { return strings.TrimSpace(file) == "" })
	switch {
	case cfg.Kube == nil:
		return nil, errors.New("kuberun: no Kubernetes client")
	case cfg.Namespace == "":
		return nil, errors.New("kuberun: no namespace for session Jobs")
	case cfg.GatewayURL == "":
		return nil, errors.New("kuberun: no gateway URL for session pods")
	case cfg.Templates[sessions.SizeLight] == "":
		return nil, fmt.Errorf("kuberun: no Job template for %s sessions", sessions.SizeLight)
	case cfg.DeadlineGrace < 0:
		return nil, errors.New("kuberun: the deadline grace is negative")
	case cfg.DeadlineGrace == 0:
		cfg.DeadlineGrace = defaultGrace
	}
	r := &Runner{cfg: cfg, now: time.Now}
	r.templates = ttlcache.NewKeyed(templateTTL, 0, readTemplate)
	probe := &sessions.Session{ID: idPrefix + strings.Repeat("0", 32), Kind: sessions.KindThread}
	for _, size := range slices.Sorted(maps.Keys(cfg.Templates)) {
		raw, err := r.templates.Get(context.Background(), cfg.Templates[size])
		if err != nil {
			return nil, fmt.Errorf("kuberun: %s sessions: %w", size, err)
		}
		if _, err := r.render(raw, jobPrefix+"probe", probe); err != nil {
			return nil, fmt.Errorf("kuberun: %s sessions: %w", size, err)
		}
	}
	return r, nil
}

func readTemplate(_ context.Context, file string) ([]byte, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("read the session Job template: %w", err)
	}
	return raw, nil
}

func sizeOf(s *sessions.Session) sessions.Size {
	if s.Harness == nil || s.Harness.Size == "" {
		return sessions.SizeLight
	}
	return s.Harness.Size
}

func (r *Runner) templateFile(size sessions.Size) string {
	if file := r.cfg.Templates[size]; file != "" {
		return file
	}
	return r.cfg.Templates[sessions.SizeLight]
}

func jobName(s *sessions.Session) (string, error) {
	if s == nil || !sessions.ValidID(s.ID) {
		return "", errors.New("kuberun: the session has no valid id")
	}
	return jobPrefix + strings.TrimPrefix(s.ID, idPrefix), nil
}

func sessionHash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:20]
}

func (r *Runner) jobsPath() string {
	return "/apis/batch/v1/namespaces/" + url.PathEscape(r.cfg.Namespace) + "/jobs"
}

func (r *Runner) corePath(resource string) string {
	return "/api/v1/namespaces/" + url.PathEscape(r.cfg.Namespace) + "/" + resource
}

func (r *Runner) labels(s *sessions.Session) map[string]any {
	return map[string]any{hashLabel: sessionHash(s.ID), kindLabel: string(s.Kind), sizeLabel: string(sizeOf(s))}
}

// Start creates the session's Job and token Secret; a Job that already runs this session counts as started.
func (r *Runner) Start(ctx context.Context, s *sessions.Session, token string) (string, error) {
	name, err := jobName(s)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", errors.New("kuberun: the session has no token")
	}
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	raw, err := r.templates.Get(ctx, r.templateFile(sizeOf(s)))
	if err != nil {
		return "", err
	}
	job, err := r.render(raw, name, s)
	if err != nil {
		return "", err
	}
	uid, err := r.createJob(ctx, name, s.ID, job)
	if err != nil {
		return "", err
	}
	if err := r.createSecret(ctx, name, uid, s, token); err != nil {
		r.rollBack(ctx, name, uid)
		return "", fmt.Errorf("create the session secret: %w", err)
	}
	return name, nil
}

func (r *Runner) createJob(ctx context.Context, name, id string, job map[string]any) (string, error) {
	op := "create job " + name
	code, body, err := r.cfg.Kube.Do(ctx, http.MethodPost, r.jobsPath(), job)
	switch {
	case err != nil:
		// The API server may have kept a Job whose creation answered with an error.
		r.rollBack(ctx, name, "")
		return "", &callError{op, err}
	case code == http.StatusConflict:
		return r.adoptJob(ctx, name, id)
	case code != http.StatusCreated && code != http.StatusOK:
		return "", statusError(op, code, body)
	}
	uid, ok := kube.UID(body)
	if !ok {
		r.rollBack(ctx, name, "")
		return "", fmt.Errorf("%s: the response has no uid", op)
	}
	return uid, nil
}

func (r *Runner) adoptJob(ctx context.Context, name, id string) (string, error) {
	var job struct {
		Metadata struct {
			UID               string            `json:"uid"`
			DeletionTimestamp string            `json:"deletionTimestamp"`
			Annotations       map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	found, err := r.get(ctx, "read job "+name, r.jobsPath()+"/"+name, &job)
	switch {
	case err != nil:
		return "", err
	case !found:
		return "", fmt.Errorf("job %s was deleted while the session started", name)
	case job.Metadata.Annotations[sessionAnnotation] != id:
		return "", fmt.Errorf("job %s already exists for another session", name)
	case job.Metadata.DeletionTimestamp != "":
		return "", fmt.Errorf("job %s is being deleted", name)
	case job.Metadata.UID == "":
		return "", fmt.Errorf("read job %s: the response has no uid", name)
	}
	return job.Metadata.UID, nil
}

func (r *Runner) createSecret(ctx context.Context, name, uid string, s *sessions.Session, token string) error {
	encoded := base64.StdEncoding.EncodeToString([]byte(token))
	secret := map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"name":   name,
			"labels": r.labels(s),
			"ownerReferences": []map[string]string{{
				"apiVersion": "batch/v1",
				"kind":       "Job",
				"name":       name,
				"uid":        uid,
			}},
		},
		"type":      "Opaque",
		"immutable": true,
		"data":      map[string]string{tokenKey: encoded},
	}
	op := "create secret " + name
	code, body, err := r.cfg.Kube.Do(ctx, http.MethodPost, r.corePath("secrets"), secret)
	switch {
	case err != nil:
		return &callError{op, err}
	case code == http.StatusCreated, code == http.StatusOK, code == http.StatusConflict:
		return nil
	}
	return statusError(op, code, body, token, encoded)
}

func (r *Runner) rollBack(ctx context.Context, name, uid string) {
	if err := r.deleteJob(context.WithoutCancel(ctx), name, uid); err != nil {
		logger.Error("the Job of a session that did not start could not be removed", jobAttr(name), logs.ErrAttr(err))
	}
}

func (r *Runner) deleteJob(ctx context.Context, name, uid string) error {
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	opts := map[string]any{
		"apiVersion":        "v1",
		"kind":              "DeleteOptions",
		"propagationPolicy": "Background",
	}
	if uid != "" {
		opts["preconditions"] = map[string]string{"uid": uid}
	}
	op := "delete job " + name
	code, body, err := r.cfg.Kube.Do(ctx, http.MethodDelete, r.jobsPath()+"/"+name, opts)
	switch {
	case err != nil:
		return &callError{op, err}
	case code/100 != 2 && code != http.StatusNotFound:
		return statusError(op, code, body)
	}
	return nil
}

// Stop deletes the session's Job and, through it, its pod and Secret.
func (r *Runner) Stop(ctx context.Context, s *sessions.Session) error {
	name, err := jobName(s)
	if err != nil {
		return err
	}
	return r.deleteJob(ctx, name, "")
}

func (r *Runner) get(ctx context.Context, op, path string, into any) (bool, error) {
	code, body, err := r.cfg.Kube.Do(ctx, http.MethodGet, path, nil)
	switch {
	case err != nil:
		return false, &callError{op, err}
	case code == http.StatusNotFound:
		return false, nil
	case code != http.StatusOK:
		return false, statusError(op, code, body)
	}
	if err := json.Unmarshal(body, into); err != nil {
		return false, fmt.Errorf("%s: %w", op, err)
	}
	return true, nil
}

// The text of a callError can reach a chat thread, so it names no address; the cause stays reachable for errors.Is.
type callError struct {
	op  string
	err error
}

func (e *callError) Error() string { return e.op + ": " + redactAddresses(e.err.Error()) }
func (e *callError) Unwrap() error { return e.err }

func statusError(op string, code int, body []byte, redact ...string) error {
	return errors.New(redactAddresses(kube.StatusError(op, code, body, redact...).Error()))
}
