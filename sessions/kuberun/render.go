package kuberun

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/sessions"
)

func (r *Runner) render(raw []byte, name string, s *sessions.Session) (map[string]any, error) {
	var job map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&job); err != nil {
		return nil, fmt.Errorf("parse the session Job template: %w", err)
	}
	if job == nil {
		return nil, errors.New("the session Job template is empty")
	}
	labels := r.labels(s)
	for _, set := range []struct {
		path   string
		values map[string]any
	}{
		{"metadata", map[string]any{"name": name, "namespace": r.cfg.Namespace}},
		{"metadata.annotations", map[string]any{sessionAnnotation: s.ID}},
		{"metadata.labels", labels},
		{"spec", map[string]any{"activeDeadlineSeconds": r.deadlineSeconds(s)}},
		{"spec.template.metadata.labels", labels},
	} {
		obj, err := kube.Walk(job, set.path)
		if err != nil {
			return nil, fmt.Errorf("session Job template: %w", err)
		}
		maps.Copy(obj, set.values)
	}
	pod, err := kube.Walk(job, "spec.template.spec")
	if err != nil {
		return nil, fmt.Errorf("session Job template: %w", err)
	}
	if err := setTokenSecret(pod, name); err != nil {
		return nil, err
	}
	container, err := mainContainer(pod)
	if err != nil {
		return nil, err
	}
	setEnv(container, gatewayEnv, r.cfg.GatewayURL)
	return job, nil
}

func (r *Runner) deadlineSeconds(s *sessions.Session) int64 {
	left := s.ExpiresAt.Sub(r.now()) + r.cfg.DeadlineGrace
	return int64(max(left, minDeadline) / time.Second)
}

func setTokenSecret(pod map[string]any, name string) error {
	volumes, _ := pod["volumes"].([]any)
	found := false
	for _, v := range volumes {
		volume, _ := v.(map[string]any)
		secret, _ := volume["secret"].(map[string]any)
		if secret["secretName"] != tokenPlaceholder {
			continue
		}
		secret["secretName"] = name
		found = true
	}
	if !found {
		return fmt.Errorf("the session Job template has no secret volume named %q", tokenPlaceholder)
	}
	return nil
}

func mainContainer(pod map[string]any) (map[string]any, error) {
	containers, _ := pod["containers"].([]any)
	if len(containers) == 0 {
		return nil, errors.New("the session Job template has no container")
	}
	for _, c := range containers {
		if container, _ := c.(map[string]any); container["name"] == sessionContainer {
			return container, nil
		}
	}
	container, ok := containers[0].(map[string]any)
	if !ok {
		return nil, errors.New("the session Job template's container is not an object")
	}
	return container, nil
}

func setEnv(container map[string]any, name, value string) {
	env, _ := container["env"].([]any)
	env = slices.DeleteFunc(env, func(e any) bool {
		entry, _ := e.(map[string]any)
		return entry["name"] == name
	})
	container["env"] = append(env, map[string]any{"name": name, "value": value})
}
