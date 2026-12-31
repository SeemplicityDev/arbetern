// Package kubepods runs each subscription in a pod of its own: a Deployment of one replica, which owns the Secret with the token.
package kubepods

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/internal/ttlcache"
	"github.com/justmike1/arbetern/subscriptions"
)

const (
	container          = "cli"
	tokenPlaceholder   = "arbetern-subscription-token"
	tokenKey           = "token"
	podLabel           = "arbetern.io/subscription"
	providerLabel      = "arbetern.io/provider"
	templateAnnotation = "arbetern.io/template"

	templateTTL  = time.Minute
	kubeTimeout  = 20 * time.Second
	podsTTL      = 5 * time.Second
	maxCached    = 256
	listPageSize = 25
)

// Config is what the pods are made from.
type Config struct {
	Kube      *kube.Client
	Namespace string
	// Templates is the directory with the Deployment template of each provider, as subscription-<provider>.json.
	Templates string
	Providers []subscriptions.Provider
}

// Cluster implements subscriptions.Pods in one namespace.
type Cluster struct {
	kube      *kube.Client
	namespace string
	setup     map[string][]string
	templates *ttlcache.Keyed[string, []byte]
	pods      *ttlcache.Keyed[string, []kube.Pod]
}

var _ subscriptions.Pods = (*Cluster)(nil)

// New reads the template of every provider and checks that a pod can be made from it.
func New(c Config) (*Cluster, error) {
	if c.Kube == nil || c.Namespace == "" {
		return nil, errors.New("kubepods: a Kubernetes client and a namespace are needed")
	}
	k := &Cluster{kube: c.Kube, namespace: c.Namespace, setup: map[string][]string{}}
	k.pods = ttlcache.NewKeyed(podsTTL, maxCached, k.listPods)
	// Read again every minute, because a new image reaches the pods only through the template.
	k.templates = ttlcache.NewKeyed(templateTTL, 0, func(_ context.Context, provider string) ([]byte, error) {
		return os.ReadFile(filepath.Join(c.Templates, "subscription-"+provider+".json"))
	})
	for _, p := range c.Providers {
		id := p.Info().ID
		k.setup[id] = p.Setup()
		if _, err := k.templates.Get(context.Background(), id); err != nil {
			return nil, fmt.Errorf("kubepods: no pod template for %s, which the helm-sessions release provides with its subscriptions.enabled: %w", id, err)
		}
		if _, _, err := k.render(context.Background(), subscriptions.PodPrefix+"probe", id); err != nil {
			return nil, fmt.Errorf("kubepods: the pod template of %s: %w", id, err)
		}
	}
	return k, nil
}

func (k *Cluster) render(ctx context.Context, name, provider string) (deployment map[string]any, version string, err error) {
	setup, ok := k.setup[provider]
	if !ok {
		return nil, "", fmt.Errorf("no pod template for %q", provider)
	}
	raw, err := k.templates.Get(ctx, provider)
	if err != nil {
		return nil, "", err
	}
	var d map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&d); err != nil || d == nil {
		return nil, "", errors.New("it is not a JSON object")
	}
	mine := map[string]any{podLabel: name, providerLabel: provider}
	for _, set := range []struct {
		path   string
		values map[string]any
	}{
		{"metadata", map[string]any{"name": name, "namespace": k.namespace}},
		{"metadata.labels", mine},
		{"spec.selector.matchLabels", map[string]any{podLabel: name}},
		{"spec.template.metadata.labels", mine},
	} {
		obj, err := kube.Walk(d, set.path)
		if err != nil {
			return nil, "", err
		}
		maps.Copy(obj, set.values)
	}
	pod, err := kube.Walk(d, "spec.template.spec")
	if err != nil {
		return nil, "", err
	}
	if err := fill(pod, name, setup); err != nil {
		return nil, "", err
	}
	if raw, err = json.Marshal(d); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	version = hex.EncodeToString(sum[:])[:20]
	meta, err := kube.Walk(d, "metadata.annotations")
	if err != nil {
		return nil, "", err
	}
	meta[templateAnnotation] = version
	return d, version, nil
}

func fill(pod map[string]any, name string, setup []string) error {
	containers, _ := pod["containers"].([]any)
	volumes, _ := pod["volumes"].([]any)
	filled := 0
	for _, c := range containers {
		if c, _ := c.(map[string]any); c["name"] == container {
			c["command"] = setup
			filled++
		}
	}
	for _, v := range volumes {
		v, _ := v.(map[string]any)
		if secret, _ := v["secret"].(map[string]any); secret["secretName"] == tokenPlaceholder {
			secret["secretName"] = name
			filled++
		}
	}
	if filled != 2 {
		return fmt.Errorf("it needs one container named %q and one volume of the Secret %q", container, tokenPlaceholder)
	}
	return nil
}

func (k *Cluster) deployments() string {
	return "/apis/apps/v1/namespaces/" + url.PathEscape(k.namespace) + "/deployments"
}

func (k *Cluster) core(resource string) string {
	return "/api/v1/namespaces/" + url.PathEscape(k.namespace) + "/" + resource
}

// Start implements subscriptions.Pods.
func (k *Cluster) Start(ctx context.Context, name, provider, token string) error {
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	d, _, err := k.render(ctx, name, provider)
	if err != nil {
		return err
	}
	op := "create deployment " + name
	code, body, err := k.kube.Do(ctx, http.MethodPost, k.deployments(), d)
	switch {
	case err != nil:
		k.rollBack(ctx, name)
		return kube.CallError(op, err)
	case code != http.StatusCreated:
		return kube.StatusError(op, code, body)
	}
	uid, ok := kube.UID(body)
	if !ok {
		k.rollBack(ctx, name)
		return fmt.Errorf("%s: the response has no uid", op)
	}
	if err := k.createSecret(ctx, name, provider, uid, token); err != nil {
		k.rollBack(ctx, name)
		return err
	}
	return nil
}

func (k *Cluster) createSecret(ctx context.Context, name, provider, uid, token string) error {
	encoded := base64.StdEncoding.EncodeToString([]byte(token))
	op := "create secret " + name
	code, body, err := k.kube.Do(ctx, http.MethodPost, k.core("secrets"), map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"name":            name,
			"labels":          map[string]string{podLabel: name, providerLabel: provider},
			"ownerReferences": []map[string]string{{"apiVersion": "apps/v1", "kind": "Deployment", "name": name, "uid": uid}},
		},
		"type":      "Opaque",
		"immutable": true,
		"data":      map[string]string{tokenKey: encoded},
	})
	switch {
	case err != nil:
		return kube.CallError(op, err)
	case code != http.StatusCreated:
		return kube.StatusError(op, code, body, token, encoded)
	}
	return nil
}

// What cannot be removed here is a pod that no subscription uses, which the keeper removes.
func (k *Cluster) rollBack(ctx context.Context, name string) {
	_ = k.Stop(context.WithoutCancel(ctx), name)
}

// Renew implements subscriptions.Pods.
func (k *Cluster) Renew(ctx context.Context, name, provider string) error {
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	d, _, err := k.render(ctx, name, provider)
	if err != nil {
		return err
	}
	op := "update deployment " + name
	code, body, err := k.kube.Do(ctx, http.MethodPut, k.deployments()+"/"+name, d)
	switch {
	case err != nil:
		return kube.CallError(op, err)
	case code != http.StatusOK:
		return kube.StatusError(op, code, body)
	}
	k.pods.Invalidate(name)
	return nil
}

// Stop implements subscriptions.Pods. The Secret goes with the Deployment that owns it.
func (k *Cluster) Stop(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	op := "delete deployment " + name
	code, body, err := k.kube.Do(ctx, http.MethodDelete, k.deployments()+"/"+name, map[string]string{"apiVersion": "v1", "kind": "DeleteOptions", "propagationPolicy": "Background"})
	switch {
	case err != nil:
		return kube.CallError(op, err)
	case code/100 != 2 && code != http.StatusNotFound:
		return kube.StatusError(op, code, body)
	}
	k.pods.Invalidate(name)
	return nil
}

// Status implements subscriptions.Pods.
func (k *Cluster) Status(ctx context.Context, name string) (subscriptions.PodStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	var d struct {
		Status struct {
			Conditions []kube.Condition `json:"conditions"`
		} `json:"status"`
	}
	found, err := k.kube.Get(ctx, "read deployment "+name, k.deployments()+"/"+name, &d)
	if err != nil || !found {
		return subscriptions.PodStatus{}, err
	}
	pods, err := k.pods.Get(ctx, name)
	if err != nil {
		return subscriptions.PodStatus{}, err
	}
	st := subscriptions.PodStatus{Present: true}
	if ready(pods) != nil {
		st.Ready = true
		return st, nil
	}
	if pod := kube.Newest(pods); pod != nil {
		st.Detail = pod.Trouble()
		return st, nil
	}
	for _, c := range d.Status.Conditions {
		if c.Type == "ReplicaFailure" && c.Status == "True" {
			st.Detail = kube.Sentence("no pod could be created", c.Reason, c.Message)
		}
	}
	return st, nil
}

func (k *Cluster) listPods(ctx context.Context, name string) ([]kube.Pod, error) {
	var list struct {
		Items []kube.Pod `json:"items"`
	}
	_, err := k.kube.Get(ctx, "list the pods of "+name, k.core("pods")+"?labelSelector="+url.QueryEscape(podLabel+"="+name), &list)
	return list.Items, err
}

func ready(pods []kube.Pod) *kube.Pod {
	return kube.Newest(slices.DeleteFunc(slices.Clone(pods), func(p kube.Pod) bool { return !p.Ready() }))
}

// List implements subscriptions.Pods.
func (k *Cluster) List(ctx context.Context) ([]subscriptions.PodRef, error) {
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	var out []subscriptions.PodRef
	next := ""
	for {
		var page struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []struct {
				Metadata struct {
					Name              string            `json:"name"`
					CreationTimestamp time.Time         `json:"creationTimestamp"`
					DeletionTimestamp string            `json:"deletionTimestamp"`
					Labels            map[string]string `json:"labels"`
					Annotations       map[string]string `json:"annotations"`
				} `json:"metadata"`
				Status struct {
					ReadyReplicas int `json:"readyReplicas"`
				} `json:"status"`
			} `json:"items"`
		}
		query := url.Values{"labelSelector": {podLabel}, "limit": {fmt.Sprint(listPageSize)}}
		if next != "" {
			query.Set("continue", next)
		}
		if _, err := k.kube.Get(ctx, "list the deployments of subscriptions", k.deployments()+"?"+query.Encode(), &page); err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			m := item.Metadata
			if m.DeletionTimestamp != "" || !strings.HasPrefix(m.Name, subscriptions.PodPrefix) {
				continue
			}
			_, version, err := k.render(ctx, m.Name, m.Labels[providerLabel])
			out = append(out, subscriptions.PodRef{Name: m.Name, Ready: item.Status.ReadyReplicas > 0, Current: err != nil || m.Annotations[templateAnnotation] == version, CreatedAt: m.CreationTimestamp})
		}
		if next = page.Metadata.Continue; next == "" {
			return out, nil
		}
	}
}

// Exec implements subscriptions.Pods.
func (k *Cluster) Exec(ctx context.Context, name string, args []string, stdin io.Reader, stdout io.Writer) error {
	pods, err := k.pods.Get(ctx, name)
	if err != nil {
		return err
	}
	pod := ready(pods)
	if pod == nil {
		k.pods.Invalidate(name)
		return errors.New("its pod is not ready")
	}
	err = k.kube.Exec(ctx, k.namespace, pod.Metadata.Name, kube.Exec{Container: container, Command: args, Stdin: stdin, Stdout: stdout, Stderr: io.Discard})
	var exit *kube.ExitError
	if err != nil && !errors.As(err, &exit) {
		k.pods.Invalidate(name)
	}
	return err
}
