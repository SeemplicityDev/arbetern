{{- define "planner.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "planner.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "planner.selectorLabels" -}}
app.kubernetes.io/name: {{ include "planner.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "planner.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "planner.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "planner.url" -}}
{{- printf "http://%s.%s.svc:%d" (include "planner.fullname" .) .Release.Namespace (int .Values.port) }}
{{- end }}

{{- /* Without kube-dns (EKS Auto Mode runs CoreDNS on every node), the resolver is the .10 address of the Service network, whose .1 the kubernetes Service always holds. */}}
{{- define "planner.clusterDNS" -}}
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
{{- fail (printf "egress.clusterDNS is empty and the cluster has no kube-dns Service to take it from, so the planner could not resolve the registry: set it to the address pods send DNS queries to (kubelet's clusterDNS, normally the .10 address of the Service network; the kubernetes Service is %s)" $api.clusterIP) }}
{{- end }}
{{- end }}
{{- end }}

{{- define "planner.dnsPeers" -}}
{{- $ip := include "planner.clusterDNS" . }}
{{- if and (not $ip) (empty .Values.egress.dns) }}
{{- fail "egress.clusterDNS and egress.dns are both empty, and a DNS rule without peers would let the planner reach port 53 anywhere: set egress.clusterDNS to the cluster DNS address" }}
{{- end }}
{{- with $ip }}
- ipBlock:
    cidr: {{ printf "%s/%s" . (ternary "128" "32" (contains ":" .)) | quote }}
{{- end }}
{{- with .Values.egress.dns }}
{{ toYaml . }}
{{- end }}
{{- end }}
