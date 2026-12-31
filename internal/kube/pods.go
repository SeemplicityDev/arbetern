package kube

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const maxDetail = 240

// Condition is one entry of an object's status.conditions.
type Condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	LastTransitionTime string `json:"lastTransitionTime"`
}

// ContainerStatus is what a pod reports of one of its containers.
type ContainerStatus struct {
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

// Pod is the part of a pod its state is read from.
type Pod struct {
	Metadata struct {
		Name              string `json:"name"`
		CreationTimestamp string `json:"creationTimestamp"`
		DeletionTimestamp string `json:"deletionTimestamp"`
	} `json:"metadata"`
	Status struct {
		Phase                 string            `json:"phase"`
		Reason                string            `json:"reason"`
		Message               string            `json:"message"`
		Conditions            []Condition       `json:"conditions"`
		InitContainerStatuses []ContainerStatus `json:"initContainerStatuses"`
		ContainerStatuses     []ContainerStatus `json:"containerStatuses"`
	} `json:"status"`
}

var imagePullReasons = []string{"ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull", "InvalidImageName", "ImageInspectError", "RegistryUnavailable"}

// Newest returns the pod created last, or nil without pods.
func Newest(pods []Pod) *Pod {
	if len(pods) == 0 {
		return nil
	}
	return &slices.SortedFunc(slices.Values(pods), func(a, b Pod) int {
		return strings.Compare(b.Metadata.CreationTimestamp, a.Metadata.CreationTimestamp)
	})[0]
}

// Ready reports whether the pod passed its readiness check and is not being shut down.
func (p *Pod) Ready() bool {
	return p.Metadata.DeletionTimestamp == "" && slices.ContainsFunc(p.Status.Conditions, func(c Condition) bool { return c.Type == "Ready" && c.Status == "True" })
}

// Detail says why the pod does not run, or what is out of the ordinary about it; it is empty when nothing is.
func (p *Pod) Detail() string {
	switch p.Status.Phase {
	case "Succeeded":
		return ""
	case "Failed":
		return p.failure()
	case "Running":
		if p.Metadata.DeletionTimestamp != "" {
			return "the pod is being shut down"
		}
		return ""
	case "Unknown":
		return "the node of the pod stopped reporting"
	}
	return p.waiting()
}

func (p *Pod) containers() []ContainerStatus {
	return slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses)
}

func (p *Pod) failure() string {
	switch {
	case p.Status.Reason == "Evicted":
		return Sentence("the pod was evicted", "", p.Status.Message)
	case p.Status.Reason != "" || p.Status.Message != "":
		return Sentence("the pod failed", p.Status.Reason, p.Status.Message)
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

func (p *Pod) waiting() string {
	scheduled := false
	for _, c := range p.Status.Conditions {
		if c.Type != "PodScheduled" {
			continue
		}
		if c.Status != "True" {
			return Sentence("the pod cannot be scheduled", c.Reason, c.Message)
		}
		scheduled = true
	}
	if held := p.held(); held != "" {
		return held
	}
	if scheduled {
		return "the pod has a node and its containers are still being created"
	}
	return "the pod is waiting for a node"
}

// Trouble says what keeps the pod from getting ready on its own; it is empty while it is only on its way.
func (p *Pod) Trouble() string {
	unscheduled := slices.ContainsFunc(p.Status.Conditions, func(c Condition) bool { return c.Type == "PodScheduled" && c.Status == "False" })
	if p.Status.Phase == "Failed" || unscheduled {
		return p.Detail()
	}
	return p.held()
}

func (p *Pod) held() string {
	for _, c := range p.containers() {
		w := c.State.Waiting
		switch {
		case w == nil || w.Reason == "" || w.Reason == "ContainerCreating" || w.Reason == "PodInitializing":
		case slices.Contains(imagePullReasons, w.Reason):
			return fmt.Sprintf("the image of the %s container cannot be pulled (%s)", c.Name, w.Reason)
		default:
			return Sentence("the "+c.Name+" container cannot start", w.Reason, w.Message)
		}
	}
	return ""
}

// Sentence puts what the cluster says of an object into words that can be shown to people: bounded, and without addresses.
func Sentence(head, reason, message string) string {
	if reason != "" {
		head += " (" + reason + ")"
	}
	message = RedactAddresses(Clean(message))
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

// RedactAddresses replaces every address in a cluster message.
func RedactAddresses(s string) string { return addressRe.ReplaceAllString(s, "<redacted>") }
