{{- define "sessions.fenceLabels" -}}
app.kubernetes.io/name: arbetern-session
app.kubernetes.io/component: session
{{- end }}

{{- define "sessions.selectorLabels" -}}
{{ include "sessions.fenceLabels" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "sessions.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "sessions.shared" -}}
{{- if eq .Values.namespace .Values.orchestrator.namespace }}true{{ end }}
{{- end }}

{{- define "sessions.serviceAccount" -}}
arbetern-session
{{- end }}

{{- define "sessions.jobTemplatesName" -}}
{{- printf "%s-job-templates" (.Release.Name | trunc 49 | trimSuffix "-") }}
{{- end }}

{{- define "sessions.image" -}}
{{- if .Values.image.digest }}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest }}
{{- else }}
{{- printf "%s:%s" .Values.image.repository .Values.image.tag }}
{{- end }}
{{- end }}

{{- define "sessions.orchestratorUser" -}}
{{- printf "system:serviceaccount:%s:%s" .Values.orchestrator.namespace .Values.orchestrator.serviceAccount }}
{{- end }}

{{- define "sessions.policyPodSelector" -}}
{{- if include "sessions.shared" . }}
podSelector:
  matchLabels:
    {{- include "sessions.fenceLabels" . | nindent 4 }}
{{- else }}
podSelector: {}
{{- end }}
{{- end }}

{{- /* Without kube-dns (EKS Auto Mode runs CoreDNS on every node), the resolver is the .10 address of the Service network, whose .1 the kubernetes Service always holds. */}}
{{- define "sessions.clusterDNS" -}}
{{- if .Values.egress.clusterDNS }}
{{- .Values.egress.clusterDNS }}
{{- else }}
{{- $kubeDNS := (lookup "v1" "Service" "kube-system" "kube-dns").spec | default dict }}
{{- $api := (lookup "v1" "Service" "default" "kubernetes").spec | default dict }}
{{- if $kubeDNS.clusterIP }}
{{- $kubeDNS.clusterIP }}
{{- else if regexMatch "^[0-9]+\\.[0-9]+\\.[0-9]+\\.1$" ($api.clusterIP | default "") }}
{{- regexReplaceAll "1$" $api.clusterIP "10" }}
{{- else if $api.clusterIP }}
{{- fail (printf "egress.clusterDNS is empty and the cluster has no kube-dns Service to take it from, so session pods could not resolve names: set it to the address pods send DNS queries to (kubelet's clusterDNS, normally the .10 address of the Service network; the kubernetes Service is %s)" $api.clusterIP) }}
{{- end }}
{{- end }}
{{- end }}

{{- define "sessions.dnsPeers" -}}
{{- $ip := include "sessions.clusterDNS" . }}
{{- if and (not $ip) (empty .Values.egress.dns) }}
{{- fail "egress.clusterDNS and egress.dns are both empty, and a DNS rule without peers would let session pods reach port 53 anywhere: set egress.clusterDNS to the cluster DNS address" }}
{{- end }}
{{- with $ip }}
- ipBlock:
    cidr: {{ printf "%s/%s" . (ternary "128" "32" (contains ":" .)) | quote }}
{{- end }}
{{- with .Values.egress.dns }}
{{ toYaml . }}
{{- end }}
{{- end }}

{{- /* The runner's session hash label counts too: the server lists a session's pods by it. */}}
{{- define "sessions.cel.labelled" -}}
{{- $of := . }}
{{- $terms := list (printf "%s.?metadata.?labels[?'arbetern.io/session-hash'].hasValue()" $of) }}
{{- range $k, $v := include "sessions.fenceLabels" $of | fromYaml }}
{{- $terms = append $terms (printf "%s.?metadata.?labels[?'%s'].orValue('') == '%s'" $of $k $v) }}
{{- end }}
{{- printf "(%s)" (join " || " $terms) }}
{{- end }}

{{- define "sessions.cel.fenced" -}}
{{- $of := . }}
{{- $terms := list }}
{{- range $k, $v := include "sessions.fenceLabels" $of | fromYaml }}
{{- $terms = append $terms (printf "%s.?metadata.?labels[?'%s'].orValue('') == '%s'" $of $k $v) }}
{{- end }}
{{- printf "(%s)" (join " && " $terms) }}
{{- end }}

{{- define "sessions.cel.labelKeys" -}}
{{- $keys := list "arbetern.io/session-hash" }}
{{- range $k, $v := include "sessions.fenceLabels" . | fromYaml }}
{{- $keys = append $keys $k }}
{{- end }}
{{- range $i, $k := $keys }}{{ if $i }}, {{ end }}'{{ $k }}'{{ end }}
{{- end }}

{{- define "sessions.cel.everyContainer" -}}
{{- printf "(variables.pod.containers.all(c, %s) && variables.pod.?initContainers.orValue([]).all(c, %s) && variables.pod.?ephemeralContainers.orValue([]).all(c, %s))" . . . }}
{{- end }}

{{- /* What Pod Security "restricted" checks: no Pod Security label covers session pods in a shared namespace. */}}
{{- define "sessions.podValidations" -}}
- expression: >-
    !variables.pod.?hostNetwork.orValue(false) && !variables.pod.?hostPID.orValue(false) &&
    !variables.pod.?hostIPC.orValue(false) &&
    {{ include "sessions.cel.everyContainer" "c.?ports.orValue([]).all(p, p.?hostPort.orValue(0) == 0)" }}
  message: "session pods must not use host namespaces or host ports"
- expression: >-
    variables.pod.?securityContext.?runAsNonRoot.orValue(false) &&
    variables.pod.?securityContext.?runAsUser.orValue(1) != 0 &&
    {{ include "sessions.cel.everyContainer" "c.?securityContext.?runAsNonRoot.orValue(true) && c.?securityContext.?runAsUser.orValue(1) != 0" }}
  message: "session pods must run as non-root: runAsNonRoot true on the pod, and no container that turns it off or runs as uid 0"
- expression: >-
    {{ include "sessions.cel.everyContainer" "c.?securityContext.?allowPrivilegeEscalation.orValue(true) == false && !c.?securityContext.?privileged.orValue(false)" }}
  message: "session containers must set allowPrivilegeEscalation: false and must not be privileged"
- expression: >-
    {{ include "sessions.cel.everyContainer" "c.?securityContext.?capabilities.?drop.orValue([]).exists(x, x == 'ALL') && c.?securityContext.?capabilities.?add.orValue([]).size() == 0" }}
  message: "session containers must drop all capabilities and add none"
- expression: >-
    variables.pod.?securityContext.?seccompProfile.?type.orValue('') in ['RuntimeDefault', 'Localhost'] &&
    {{ include "sessions.cel.everyContainer" "c.?securityContext.?seccompProfile.?type.orValue('RuntimeDefault') in ['RuntimeDefault', 'Localhost']" }}
  message: "session pods must run under the RuntimeDefault or a Localhost seccomp profile"
- expression: >-
    variables.pod.?volumes.orValue([]).all(v, has(v.emptyDir) || has(v.secret))
  message: "session pods may have only emptyDir and Secret volumes"
- expression: >-
    variables.pod.?securityContext.?sysctls.orValue([]).size() == 0 &&
    !variables.pod.?securityContext.?windowsOptions.?hostProcess.orValue(false) &&
    variables.pod.?securityContext.?appArmorProfile.?type.orValue('') != 'Unconfined' &&
    variables.pod.?securityContext.?seLinuxOptions.?user.orValue('') == '' &&
    variables.pod.?securityContext.?seLinuxOptions.?role.orValue('') == '' &&
    variables.pod.?securityContext.?seLinuxOptions.?type.orValue('') in ['', 'container_t', 'container_init_t', 'container_kvm_t', 'container_engine_t'] &&
    !variables.annotations.exists(k, k.startsWith('container.apparmor.security.beta.kubernetes.io/') && variables.annotations[k] == 'unconfined') &&
    {{ include "sessions.cel.everyContainer" "!c.?securityContext.?windowsOptions.?hostProcess.orValue(false) && c.?securityContext.?procMount.orValue('Default') == 'Default' && c.?securityContext.?appArmorProfile.?type.orValue('') != 'Unconfined' && c.?securityContext.?seLinuxOptions.?user.orValue('') == '' && c.?securityContext.?seLinuxOptions.?role.orValue('') == '' && c.?securityContext.?seLinuxOptions.?type.orValue('') in ['', 'container_t', 'container_init_t', 'container_kvm_t', 'container_engine_t']" }}
  message: "session pods must not set sysctls, host processes, an unmasked /proc, an Unconfined AppArmor profile or SELinux options beyond a container type"
{{- end }}

{{/*
Fails the render when the fence would be incomplete or would lock out its own installer.
*/}}
{{- define "sessions.validate" -}}
{{- if not (.Capabilities.APIVersions.Has "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy") }}
{{- fail "the cluster does not report admissionregistration.k8s.io/v1 ValidatingAdmissionPolicy, so the admission rules that fence session pods cannot be installed; this chart refuses to render without them (helm template: pass --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy)" }}
{{- end }}
{{- if and (not (include "sessions.shared" .)) (eq .Values.namespace .Release.Namespace) }}
{{- fail "install this release outside a separate sessions namespace (for example in orchestrator.namespace): that namespace admits only session Secrets, so Helm could not store its release there; to run session pods next to arbetern, set namespace to orchestrator.namespace" }}
{{- end }}
{{- end }}
