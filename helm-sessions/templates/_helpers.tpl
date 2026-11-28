{{- define "sessions.selectorLabels" -}}
app.kubernetes.io/name: arbetern-session
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: session
{{- end }}

{{- define "sessions.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "sessions.serviceAccount" -}}
arbetern-session
{{- end }}

{{- define "sessions.jobTemplatesName" -}}
{{- printf "%s-job-templates" (.Release.Name | trunc 49 | trimSuffix "-") }}
{{- end }}

{{- define "sessions.image" -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest }}
{{- end }}

{{- define "sessions.orchestratorUser" -}}
{{- printf "system:serviceaccount:%s:%s" .Values.orchestrator.namespace .Values.orchestrator.serviceAccount }}
{{- end }}

{{/*
Fails the render when the fence would be incomplete or would lock out its own installer.
*/}}
{{- define "sessions.validate" -}}
{{- if not (.Capabilities.APIVersions.Has "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy") }}
{{- fail "the cluster does not report admissionregistration.k8s.io/v1 ValidatingAdmissionPolicy, so the admission rules that fence session pods cannot be installed; this chart refuses to render without them (helm template: pass --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy)" }}
{{- end }}
{{- if eq .Values.namespace .Values.orchestrator.namespace }}
{{- fail "namespace must differ from orchestrator.namespace: session pods never share a namespace with arbetern" }}
{{- end }}
{{- if eq .Values.namespace .Release.Namespace }}
{{- fail "install this release outside the sessions namespace (for example in orchestrator.namespace): the namespace admits only session Secrets, so Helm could not store its release there" }}
{{- end }}
{{- end }}
