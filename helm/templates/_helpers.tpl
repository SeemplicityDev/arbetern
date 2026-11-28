{{/*
Expand the name of the chart.
*/}}
{{- define "arbetern.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "arbetern.fullname" -}}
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

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "arbetern.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "arbetern.labels" -}}
helm.sh/chart: {{ include "arbetern.chart" . }}
{{ include "arbetern.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "arbetern.selectorLabels" -}}
app.kubernetes.io/name: {{ include "arbetern.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Create the name of the service account to use
*/}}
{{- define "arbetern.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "arbetern.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "arbetern.image" -}}
{{- if .Values.image.digest }}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest }}
{{- else }}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default .Chart.AppVersion) }}
{{- end }}
{{- end }}

{{/*
Renders a number without the exponent Helm gives large integers from a values file.
*/}}
{{- define "arbetern.envValue" -}}
{{- if kindIs "float64" . }}{{ printf "%.0f" . }}{{ else }}{{ . }}{{ end }}
{{- end }}

{{- define "arbetern.sessions.gatewayName" -}}
{{- printf "%s-sessions-gateway" (include "arbetern.fullname" . | trunc 46 | trimSuffix "-") }}
{{- end }}

{{- define "arbetern.sessions.gatewayURL" -}}
{{- if .Values.sessions.gateway.url }}
{{- .Values.sessions.gateway.url | trimSuffix "/" }}
{{- else }}
{{- printf "http://%s.%s.svc:%d" (include "arbetern.sessions.gatewayName" .) .Release.Namespace (int .Values.sessions.gateway.port) }}
{{- end }}
{{- end }}

{{- define "arbetern.sessions.templatesDir" -}}
/etc/arbetern/sessions
{{- end }}

{{- define "arbetern.oauth2Proxy.enabled" -}}
{{- if (index .Values "oauth2-proxy" | default dict).enabled }}true{{ end }}
{{- end }}

{{- define "arbetern.oauth2Proxy.name" -}}
{{- (index .Values "oauth2-proxy").nameOverride | default "oauth2-proxy" }}
{{- end }}

{{/*
Mirrors the subchart's own fullname, which a parent chart cannot include with the subchart's values.
*/}}
{{- define "arbetern.oauth2Proxy.fullname" -}}
{{- $o := index .Values "oauth2-proxy" }}
{{- $name := include "arbetern.oauth2Proxy.name" . }}
{{- if $o.fullnameOverride }}
{{- $o.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}

{{- define "arbetern.oauth2Proxy.backend" -}}
{{- printf "%s:%d" (include "arbetern.oauth2Proxy.fullname" .) (int (((index .Values "oauth2-proxy").service | default dict).portNumber | default 80)) }}
{{- end }}

{{/*
The Service that Ingress and HTTPRoute send console traffic to, as "<name>:<port>".
*/}}
{{- define "arbetern.console.backend" -}}
{{- $proxy := .Values.console.authProxy }}
{{- if $proxy.bypass }}
{{- printf "%s:%d" (include "arbetern.fullname" .) (int .Values.service.port) }}
{{- else if $proxy.service.name }}
{{- printf "%s:%d" $proxy.service.name (int $proxy.service.port) }}
{{- else if include "arbetern.oauth2Proxy.enabled" . }}
{{- include "arbetern.oauth2Proxy.backend" . }}
{{- else }}
{{- fail "ingress and httpRoute send console traffic to an auth proxy, and none is configured: set oauth2-proxy.enabled for the bundled one, console.authProxy.service.name for your own, or console.authProxy.bypass when the load balancer itself signs people in and sets X-Auth-Request-Email" }}
{{- end }}
{{- end }}

{{/*
Fails the render on values arbetern would reject at startup, on settings that no longer exist, and on a console exposed without a trustworthy identity.
*/}}
{{- define "arbetern.validate" -}}
{{- $env := .Values.env | default dict }}
{{- $removed := dict "headroom" "the compression sidecar is gone" "modelRouter" "the model router sidecar is gone; the planner is its own release (helm-planner) and is set under planner" "customConfigs" "named agents are gone; who may use what is granted in the access policy (access.admins may edit it)" "customCredentials" "per-agent credentials are gone; integrations are granted per person in the access policy" "mcp" "MCP connector management is a role in the access policy" "backendView" "the backend view is a role in the access policy" }}
{{- range $key, $why := $removed }}
{{- if hasKey $.Values $key }}
{{- fail (printf "%s is no longer a value of this chart: %s. Remove it from your values." $key $why) }}
{{- end }}
{{- end }}
{{- range $key := list "sessions" "gateway" "networkPolicy" "adminTeams" "adminEmails" }}
{{- if hasKey $.Values.projects $key }}
{{- fail (printf "projects.%s is no longer a value of this chart: project runs are sessions (see sessions and the helm-sessions chart), and who may manage projects is granted in the access policy. Only projects.enabled remains." $key) }}
{{- end }}
{{- end }}
{{- $gone := dict "SLACK_SIGNING_SECRET" "" "GENERAL_MODEL" "models.general" "CODE_MODEL" "models.code" "LIGHT_MODEL" "models.fast" "HEAVY_MODEL" "models.heavy" "AZURE_OPEN_AI_ENDPOINT" "" "AZURE_API_KEY" "" "CHAT_RETENTION" "" "THREAD_SESSION_TTL" "sessions.idleTimeout" "MAX_TOOL_ROUNDS" "sessions.maxSteps" "AGENTS_DIR" "" "AGENT_CREDENTIALS_DIR" "" "CUSTOM_CONFIG_DIR" "" "PROJECTS_NAMESPACE" "sessions.namespace" "PROJECTS_JOB_TEMPLATE" "sessions.jobTemplates" "PROJECTS_GATEWAY_URL" "sessions.gateway.url" "PROJECTS_GATEWAY_PORT" "sessions.gateway.port" "PROJECTS_MODEL" "models.code" }}
{{- $owned := dict "TRUSTED_PROXY_CIDRS" "console.trustedProxyCIDRs" "ACCESS_ADMINS" "access.admins" "PROJECTS_ENABLED" "projects.enabled" "S3_BACKEND_ARN" "state.s3.arn" "S3_VECTORS_INDEX_ARN" "state.vectors.indexArn" "EMBEDDING_MODEL" "state.vectors.embeddingModel" "EMBEDDING_DIMENSIONS" "state.vectors.dimensions" "GOMEMLIMIT" "goRuntime.goMemLimit" "GOGC" "goRuntime.goGC" "MODEL_FAST" "models.fast" "MODEL_GENERAL" "models.general" "MODEL_CODE" "models.code" "MODEL_HEAVY" "models.heavy" }}
{{- range $name, $value := $env }}
{{- if or (hasKey $gone $name) (regexMatch "^(MODEL_ROUTER_|HEADROOM_|MCP_ADMIN_|BACKEND_VIEW_|PROJECTS_ADMIN_)" $name) }}
{{- $instead := get $gone $name }}
{{- fail (printf "env.%s is no longer read by arbetern%s. Remove it from your values." $name (ternary (printf "; use %s" $instead) "" (ne $instead ""))) }}
{{- end }}
{{- if or (hasKey $owned $name) (regexMatch "^(SESSIONS_|PLANNER_|WORKFLOWS_GITOPS_|DASHBOARDS_GITOPS_)" $name) }}
{{- fail (printf "env.%s is set by the chart from %s; set it there, not under env" $name (get $owned $name | default "its own block (sessions, planner, workflows.gitops or dashboards.gitops)")) }}
{{- end }}
{{- end }}
{{- $port := int .Values.containerPort }}
{{- if ne $port (int (get $env "PORT")) }}
{{- fail "env.PORT must equal containerPort: the probes and the console Service use the container port" }}
{{- end }}
{{- $gateway := int .Values.sessions.gateway.port }}
{{- if or (lt $gateway 1) (gt $gateway 65535) (eq $gateway $port) }}
{{- fail "sessions.gateway.port must be a port from 1 to 65535 that differs from containerPort" }}
{{- end }}
{{- if not .Values.sessions.namespace }}
{{- fail "sessions.namespace is required: the namespace of the helm-sessions release, where session Jobs are created" }}
{{- end }}
{{- if eq .Values.sessions.namespace .Release.Namespace }}
{{- fail "sessions.namespace must differ from the release namespace: session pods never share a namespace with arbetern" }}
{{- end }}
{{- with .Values.sessions.jobTemplates }}
{{- if not (and .configMap .light .code) }}
{{- fail "sessions.jobTemplates.configMap, .light and .code are required: the ConfigMap helm-sessions creates (<its release name>-job-templates) and its keys light.json and code.json" }}
{{- end }}
{{- end }}
{{- if not .Values.sessions.podSelector }}
{{- fail "sessions.podSelector must not be empty: it is what limits the gateway port to session pods" }}
{{- end }}
{{- if and .Values.serviceAccount.create (not .Values.serviceAccount.automount) }}
{{- fail "serviceAccount.automount must stay true: arbetern creates session Jobs with its service account token" }}
{{- end }}
{{- range .Values.access.admins }}
{{- if not (regexMatch "^(group|user|email|domain):[^\\s,]+$" (toString .)) }}
{{- fail (printf "access.admins entry %q must be group:<Slack user group ID>, user:<Slack user ID>, email:<address> or domain:<domain>" (toString .)) }}
{{- end }}
{{- end }}
{{- if .Values.createSecret }}
{{- range $key := list "slack-bot-token" "slack-app-token" "anthropic-api-key" }}
{{- if not (get $.Values.secretValues $key) }}
{{- fail (printf "secretValues.%s is required when createSecret is true" $key) }}
{{- end }}
{{- end }}
{{- end }}
{{- if hasKey .Values.secretValues "slack-signing-secret" }}
{{- fail "secretValues.slack-signing-secret is no longer used: Slack reaches arbetern over Socket Mode only (slack-app-token). Remove it from your values." }}
{{- end }}
{{- if or .Values.ingress.enabled .Values.httpRoute.enabled (include "arbetern.oauth2Proxy.enabled" .) }}
{{- if not .Values.console.trustedProxyCIDRs }}
{{- fail "console.trustedProxyCIDRs is required when ingress, httpRoute or oauth2-proxy is enabled: list the address range the auth proxy connects from (for the bundled oauth2-proxy, the pod network). Without it every console request is anonymous and the console API answers 401." }}
{{- end }}
{{- end }}
{{- if include "arbetern.oauth2Proxy.enabled" . }}
{{- $o := index .Values "oauth2-proxy" }}
{{- $alpha := $o.alphaConfig | default dict }}
{{- $data := $alpha.configData | default dict }}
{{- if not $alpha.enabled }}
{{- fail "oauth2-proxy.alphaConfig.enabled must be true: the proxy sends X-Auth-Request-Email to arbetern only through alphaConfig injectRequestHeaders" }}
{{- end }}
{{- if regexMatch "(?m)^\\s*(upstreams|upstream_timeout|set_xauthrequest|pass_user_headers|provider|client_id|client_secret)\\s*=" (toString (($o.config | default dict).configFile | default "")) }}
{{- fail "oauth2-proxy.config.configFile still carries legacy options (upstreams, upstream_timeout, set_xauthrequest, pass_user_headers, provider, client_id or client_secret). They moved to oauth2-proxy.alphaConfig.configData; copy the configFile block from this chart's values.yaml and keep only your email_domains." }}
{{- end }}
{{- $injected := false }}
{{- range ($data.injectRequestHeaders | default list) }}
{{- if and (eq (toString .name) "X-Auth-Request-Email") (not .preserveRequestValue) }}
{{- range (.values | default list) }}
{{- if eq (toString ((.claimSource | default dict).claim)) "email" }}
{{- $injected = true }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
{{- if not $injected }}
{{- fail "oauth2-proxy.alphaConfig.configData.injectRequestHeaders must set X-Auth-Request-Email from the email claim (values: [{claimSource: {claim: email}}]) without preserveRequestValue: it is the header arbetern takes the signed-in person from, and a copy sent by the client has to be dropped" }}
{{- end }}
{{- $upstream := false }}
{{- range (($data.upstreamConfig | default dict).upstreams | default list) }}
{{- if regexMatch (printf "^http://%s(\\.[a-z0-9.-]+)?:%d/?$" (include "arbetern.fullname" $ | replace "." "\\.") (int $.Values.service.port)) (toString .uri) }}
{{- $upstream = true }}
{{- end }}
{{- end }}
{{- if not $upstream }}
{{- fail (printf "oauth2-proxy.alphaConfig.configData.upstreamConfig.upstreams has no entry for the console Service: set one uri to http://%s:%d" (include "arbetern.fullname" .) (int .Values.service.port)) }}
{{- end }}
{{- end }}
{{- end }}
