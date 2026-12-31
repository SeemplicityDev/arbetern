package kuberun

import (
	"context"
	"net/url"
	"slices"

	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/sessions"
)

type jobObject struct {
	Status struct {
		Active     int              `json:"active"`
		Succeeded  int              `json:"succeeded"`
		Failed     int              `json:"failed"`
		Conditions []kube.Condition `json:"conditions"`
	} `json:"status"`
}

// Status reports what the cluster says about the session's Job and pod.
func (r *Runner) Status(ctx context.Context, s *sessions.Session) (sessions.RunnerStatus, error) {
	name, err := jobName(s)
	if err != nil {
		return sessions.RunnerStatus{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, kubeTimeout)
	defer cancel()
	var job jobObject
	found, err := r.cfg.Kube.Get(ctx, "read job "+name, r.jobsPath()+"/"+name, &job)
	if err != nil || !found {
		return sessions.RunnerStatus{}, err
	}
	var pods struct {
		Items []kube.Pod `json:"items"`
	}
	selector := url.QueryEscape(hashLabel + "=" + sessionHash(s.ID))
	if _, err := r.cfg.Kube.Get(ctx, "list the pods of job "+name, r.corePath("pods")+"?labelSelector="+selector, &pods); err != nil {
		return sessions.RunnerStatus{}, err
	}
	return describe(&job, kube.Newest(pods.Items)), nil
}

func (j *jobObject) condition(types ...string) *kube.Condition {
	for i, c := range j.Status.Conditions {
		if c.Status == "True" && slices.Contains(types, c.Type) {
			return &j.Status.Conditions[i]
		}
	}
	return nil
}

func describe(job *jobObject, pod *kube.Pod) sessions.RunnerStatus {
	failed := job.condition("Failed", "FailureTarget")
	switch {
	// The Job controller kills the pod at the deadline, so the pod's own exit says less than the Job does.
	case failed != nil && failed.Reason == "DeadlineExceeded":
		return sessions.RunnerStatus{Present: true, Phase: sessions.PhaseFailed, Detail: "the session ran past the deadline of its Job"}
	case pod != nil && pod.Status.Phase == "Failed":
		return describePod(pod)
	case failed != nil:
		return sessions.RunnerStatus{Present: true, Phase: sessions.PhaseFailed, Detail: kube.Sentence("the session's Job failed", failed.Reason, failed.Message)}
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
	var latest *kube.Condition
	for i, c := range job.Status.Conditions {
		if c.Status == "True" && (latest == nil || c.LastTransitionTime >= latest.LastTransitionTime) {
			latest = &job.Status.Conditions[i]
		}
	}
	if latest == nil {
		return "no pod was created for the session; a quota or an admission rule may have refused it"
	}
	return kube.Sentence("no pod was created for the session", latest.Reason, latest.Message)
}

func describePod(p *kube.Pod) sessions.RunnerStatus {
	st := sessions.RunnerStatus{Present: true, Detail: p.Detail()}
	switch p.Status.Phase {
	case "Succeeded":
		st.Phase = sessions.PhaseSucceeded
	case "Failed":
		st.Phase = sessions.PhaseFailed
	case "Running", "Unknown":
		st.Phase = sessions.PhaseRunning
	default:
		st.Phase = sessions.PhasePending
	}
	return st
}
