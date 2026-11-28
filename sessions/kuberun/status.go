package kuberun

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/sessions"
)

const maxDetail = 240

type condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	LastTransitionTime string `json:"lastTransitionTime"`
}

type jobObject struct {
	Status struct {
		Active     int         `json:"active"`
		Succeeded  int         `json:"succeeded"`
		Failed     int         `json:"failed"`
		Conditions []condition `json:"conditions"`
	} `json:"status"`
}

type containerStatus struct {
	Name  string `json:"name"`
	State struct {
		Waiting *struct {
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"waiting"`
		Terminated *struct {
			Reason   string `json:"reason"`
			ExitCode int    `json:"exitCode"`
		} `json:"terminated"`
	} `json:"state"`
}

type podObject struct {
	Metadata struct {
		CreationTimestamp string `json:"creationTimestamp"`
		DeletionTimestamp string `json:"deletionTimestamp"`
	} `json:"metadata"`
	Status struct {
		Phase                 string            `json:"phase"`
		Reason                string            `json:"reason"`
		Message               string            `json:"message"`
		Conditions            []condition       `json:"conditions"`
		InitContainerStatuses []containerStatus `json:"initContainerStatuses"`
		ContainerStatuses     []containerStatus `json:"containerStatuses"`
	} `json:"status"`
}

var imagePullReasons = []string{"ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull", "InvalidImageName", "ImageInspectError", "RegistryUnavailable"}

// Status reports what the cluster says about the session's Job and pod.
func (r *Runner) Status(ctx context.Context, s *sessions.Session) (sessions.RunnerStatus, error) {
	name, err := jobName(s)
	if err != nil {
		return sessions.RunnerStatus{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	var job jobObject
	found, err := r.get(ctx, "read job "+name, r.jobsPath()+"/"+name, &job)
	if err != nil || !found {
		return sessions.RunnerStatus{}, err
	}
	var pods struct {
		Items []podObject `json:"items"`
	}
	selector := url.QueryEscape(hashLabel + "=" + sessionHash(s.ID))
	if _, err := r.get(ctx, "list the pods of job "+name, r.corePath("pods")+"?labelSelector="+selector, &pods); err != nil {
		return sessions.RunnerStatus{}, err
	}
	return describe(&job, newest(pods.Items)), nil
}

func newest(pods []podObject) *podObject {
	if len(pods) == 0 {
		return nil
	}
	return &slices.SortedFunc(slices.Values(pods), func(a, b podObject) int {
		return strings.Compare(b.Metadata.CreationTimestamp, a.Metadata.CreationTimestamp)
	})[0]
}

func (j *jobObject) condition(types ...string) *condition {
	for i, c := range j.Status.Conditions {
		if c.Status == "True" && slices.Contains(types, c.Type) {
			return &j.Status.Conditions[i]
		}
	}
	return nil
}

func describe(job *jobObject, pod *podObject) sessions.RunnerStatus {
	failed := job.condition("Failed", "FailureTarget")
	switch {
	// The Job controller kills the pod at the deadline, so the pod's own exit says less than the Job does.
	case failed != nil && failed.Reason == "DeadlineExceeded":
		return sessions.RunnerStatus{Present: true, Phase: sessions.PhaseFailed, Detail: "the session ran past the deadline of its Job"}
	case pod != nil && pod.Status.Phase == "Failed":
		return describePod(pod)
	case failed != nil:
		return sessions.RunnerStatus{Present: true, Phase: sessions.PhaseFailed, Detail: sentence("the session's Job failed", failed.Reason, failed.Message)}
	case job.Status.Succeeded > 0 || job.condition("Complete", "SuccessCriteriaMet") != nil:
		return sessions.RunnerStatus{Present: true, Phase: sessions.PhaseSucceeded}
	case pod == nil:
		return sessions.RunnerStatus{Present: true, Phase: sessions.PhasePending, Detail: describeNoPod(job)}
	}
	return describePod(pod)
}

func describeNoPod(job *jobObject) string {
	if job.Status.Active+job.Status.Succeeded+job.Status.Failed > 0 {
		return "the session's pod no longer exists"
	}
	var latest *condition
	for i, c := range job.Status.Conditions {
		if c.Status == "True" && (latest == nil || c.LastTransitionTime >= latest.LastTransitionTime) {
			latest = &job.Status.Conditions[i]
		}
	}
	if latest == nil {
		return "no pod was created for the session; a quota or an admission rule may have refused it"
	}
	return sentence("no pod was created for the session", latest.Reason, latest.Message)
}

func describePod(p *podObject) sessions.RunnerStatus {
	st := sessions.RunnerStatus{Present: true}
	switch p.Status.Phase {
	case "Succeeded":
		st.Phase = sessions.PhaseSucceeded
	case "Failed":
		st.Phase, st.Detail = sessions.PhaseFailed, podFailure(p)
	case "Running":
		st.Phase = sessions.PhaseRunning
		if p.Metadata.DeletionTimestamp != "" {
			st.Detail = "the pod is being shut down"
		}
	case "Unknown":
		st.Phase, st.Detail = sessions.PhaseRunning, "the node of the pod stopped reporting"
	default:
		st.Phase, st.Detail = sessions.PhasePending, podWaiting(p)
	}
	return st
}

func (p *podObject) containers() []containerStatus {
	return slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses)
}

func podFailure(p *podObject) string {
	switch {
	case p.Status.Reason == "Evicted":
		return sentence("the pod was evicted", "", p.Status.Message)
	case p.Status.Reason != "" || p.Status.Message != "":
		return sentence("the pod failed", p.Status.Reason, p.Status.Message)
	}
	for _, c := range p.containers() {
		t := c.State.Terminated
		if t == nil || t.ExitCode == 0 {
			continue
		}
		how := "failed"
		if t.Reason == "OOMKilled" {
			how = "ran out of memory"
		}
		return fmt.Sprintf("the %s container %s (%s, exit code %d)", c.Name, how, t.Reason, t.ExitCode)
	}
	return "the pod failed"
}

func podWaiting(p *podObject) string {
	scheduled := false
	for _, c := range p.Status.Conditions {
		if c.Type != "PodScheduled" {
			continue
		}
		if c.Status != "True" {
			return sentence("the pod cannot be scheduled", c.Reason, c.Message)
		}
		scheduled = true
	}
	for _, c := range p.containers() {
		w := c.State.Waiting
		switch {
		case w == nil || w.Reason == "" || w.Reason == "ContainerCreating" || w.Reason == "PodInitializing":
		case slices.Contains(imagePullReasons, w.Reason):
			return fmt.Sprintf("the image of the %s container cannot be pulled (%s)", c.Name, w.Reason)
		default:
			return sentence("the "+c.Name+" container cannot start", w.Reason, w.Message)
		}
	}
	if scheduled {
		return "the pod has a node and its containers are still being created"
	}
	return "the pod is waiting for a node"
}

func sentence(head, reason, message string) string {
	if reason != "" {
		head += " (" + reason + ")"
	}
	message = redactAddresses(kube.Clean(message))
	if message == "" {
		return head
	}
	if len(message) > maxDetail {
		message = strings.ToValidUTF8(message[:maxDetail], "") + "..."
	}
	return head + ": " + message
}

// Cluster messages can carry URLs, IP addresses, cluster-internal host names and image references with their registry.
var addressRe = regexp.MustCompile(strings.Join([]string{
	`https?://[^\s"']+`,
	`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`,
	`\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:svc|local|internal)\b(?::\d+)?`,
	`\b[a-z0-9-]+(?:\.[a-z0-9-]+)+(?::\d+)?/[^\s"']+[:@][^\s"']+`,
}, "|"))

func redactAddresses(s string) string { return addressRe.ReplaceAllString(s, "<redacted>") }
