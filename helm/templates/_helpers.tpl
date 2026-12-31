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

{{/*
"true" when the pod has an IAM role of its own, which the static AWS keys must not shadow in the default credential chain.
*/}}
{{- define "arbetern.podRole" -}}
{{- if or .Values.crossplane.enabled (hasKey (.Values.serviceAccount.annotations | default dict) "eks.amazonaws.com/role-arn") -}}
true
{{- end -}}
{{- end }}

{{- define "arbetern.crossplane.roleArn" -}}
{{- printf "arn:aws:iam::%s:role%s%s" (toString .Values.crossplane.accountId) .Values.crossplane.rolePath .Values.crossplane.roleName -}}
{{- end }}

{{/*
The state bucket and the key prefix under it that state.s3.arn names, as JSON with "bucket" and "prefix"; both are empty for the in-memory backend.
*/}}
{{- define "arbetern.state.location" -}}
{{- $state := regexReplaceAll "^arn:aws[a-z-]*:s3:::" (toString .Values.state.s3.arn) "" | trimPrefix "s3://" | trimSuffix "/" -}}
{{- if or (not $state) (eq $state "memory") -}}
{{- dict "bucket" "" "prefix" "" | toJson -}}
{{- else -}}
{{- $bucket := first (splitList "/" $state) -}}
{{- dict "bucket" $bucket "prefix" (trimPrefix $bucket $state | trimPrefix "/") | toJson -}}
{{- end -}}
{{- end }}

{{/*
The region, the vector bucket and the index that state.vectors.indexArn names, as JSON, with the bucket's own ARN; "ok" is false for a value that is not such an ARN.
*/}}
{{- define "arbetern.state.vectorIndex" -}}
{{- $arn := toString .Values.state.vectors.indexArn -}}
{{- if regexMatch "^arn:aws[a-z-]*:s3vectors:[a-z0-9-]+:[0-9]{12}:bucket/[a-z0-9-]+/index/[a-z0-9.-]+$" $arn -}}
{{- $fields := splitList ":" $arn -}}
{{- $path := splitList "/" (index $fields 5) -}}
{{- dict "ok" true "region" (index $fields 3) "bucket" (index $path 1) "index" (index $path 3) "bucketArn" (regexFind "^.*:bucket/[a-z0-9-]+" $arn) | toJson -}}
{{- else -}}
{{- dict "ok" false | toJson -}}
{{- end -}}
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

{{- /* "true" for a value that was given, a 0 included, which "if" and "with" take for empty. */}}
{{- define "arbetern.given" -}}
{{- if not (or (kindIs "invalid" .) (eq (toString .) "")) }}true{{ end }}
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

{{- define "arbetern.subscriptions.prefix" -}}
arbetern-subscription-
{{- end }}

{{- define "arbetern.subscriptions.serviceAccount" -}}
arbetern-subscription
{{- end }}

{{- define "arbetern.subscriptions.templatesName" -}}
{{- printf "%s-subscription-templates" (include "arbetern.fullname" .) }}
{{- end }}

{{- define "arbetern.subscriptions.templatesDir" -}}
/etc/arbetern/subscriptions
{{- end }}

{{- define "arbetern.subscriptions.fenceLabels" -}}
app.kubernetes.io/name: arbetern-subscription
app.kubernetes.io/component: subscription
{{- end }}

{{- /* The providers a subscription can be connected to, by the names of their values. */}}
{{- define "arbetern.subscriptions.providers" -}}
["claude"]
{{- end }}

{{- /* Takes the image values of a provider. */}}
{{- define "arbetern.subscriptions.image" -}}
{{- if .digest }}
{{- printf "%s@%s" .repository .digest }}
{{- else }}
{{- printf "%s:%s" .repository .tag }}
{{- end }}
{{- end }}

{{- define "arbetern.subscriptions.images" -}}
{{- $images := list }}
{{- range include "arbetern.subscriptions.providers" . | fromJsonArray }}
{{- $images = append $images (include "arbetern.subscriptions.image" (index $.Values.subscriptions .).image) }}
{{- end }}
{{- $images | toJson }}
{{- end }}

{{- /* Empty where it is neither set nor found: the pods then resolve names only through pods labelled k8s-app: kube-dns. */}}
{{- define "arbetern.subscriptions.clusterDNS" -}}
{{- if .Values.subscriptions.clusterDNS }}
{{- .Values.subscriptions.clusterDNS }}
{{- else }}
{{- $kubeDNS := (lookup "v1" "Service" "kube-system" "kube-dns").spec | default dict }}
{{- $api := (lookup "v1" "Service" "default" "kubernetes").spec | default dict }}
{{- if $kubeDNS.clusterIP }}
{{- $kubeDNS.clusterIP }}
{{- else if regexMatch "^[0-9]+\\.[0-9]+\\.[0-9]+\\.1$" ($api.clusterIP | default "") }}
{{- regexReplaceAll "1$" $api.clusterIP "10" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "arbetern.subscriptions.validate" -}}
{{- if not (.Capabilities.APIVersions.Has "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy") }}
{{- fail "subscriptions.enabled needs admissionregistration.k8s.io/v1 ValidatingAdmissionPolicy, which this cluster does not report: without it nothing would keep others out of the pods that hold people's tokens (helm template: pass --api-versions admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy)" }}
{{- end }}
{{- range include "arbetern.subscriptions.providers" . | fromJsonArray }}
{{- $of := index $.Values.subscriptions . }}
{{- if not (and $of.image.repository (or $of.image.digest $of.image.tag)) }}
{{- fail (printf "subscriptions.enabled needs subscriptions.%s.image: a repository, and a digest or a tag" .) }}
{{- end }}
{{- if not $of.egressCIDRs }}
{{- fail (printf "subscriptions.%s.egressCIDRs is empty, and a rule without destinations would let its pods reach port 443 anywhere: list the addresses of the provider's API" .) }}
{{- end }}
{{- end }}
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

{{- define "arbetern.proxySecret.enabled" -}}
{{- if or .Values.console.proxySecret (include "arbetern.oauth2Proxy.enabled" .) }}true{{ end }}
{{- end }}

{{/*
Only the release name, because oauth2-proxy's extraEnv names this Secret from inside the subchart, where the parent's helpers do not apply.
*/}}
{{- define "arbetern.proxySecret.name" -}}
{{- printf "%s-proxy-secret" .Release.Name }}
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
The variable a secretValues key mcp-<name> is exported as, MCP_<NAME>, which connector headers read as ${MCP_<NAME>}.
*/}}
{{- define "arbetern.mcpEnvName" -}}
{{- . | upper | replace "-" "_" -}}
{{- end }}

{{/*
Where the session gateway sends model calls: anthropic (the default) or databricks.
*/}}
{{- define "arbetern.modelProvider" -}}
{{- .Values.models.provider | default "anthropic" | lower -}}
{{- end }}

{{/*
The GitOps sync settings of one kind of descriptor, given its kind and its gitops values.
*/}}
{{- define "arbetern.gitopsEnv" -}}
{{- $kind := .kind -}}
{{- $prefix := printf "%s_GITOPS" (upper $kind) -}}
{{- with .gitops -}}
{{- if .enabled -}}
{{- if .owner -}}
- name: {{ $prefix }}_OWNER
  value: "{{ .owner }}"
{{ end -}}
- name: {{ $prefix }}_REPO
  value: "{{ required (printf "%s.gitops.repo is required when %s.gitops.enabled" $kind $kind) .repo }}"
{{- if .branch }}
- name: {{ $prefix }}_BRANCH
  value: "{{ .branch }}"
{{- end }}
{{- if .basePath }}
- name: {{ $prefix }}_BASE_PATH
  value: "{{ .basePath }}"
{{- end }}
{{- if .interval }}
- name: {{ $prefix }}_INTERVAL
  value: "{{ .interval }}"
{{- end }}
- name: {{ $prefix }}_PRUNE
  value: {{ ne (toString .prune) "false" | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Fails the render on values arbetern would reject at startup and on a console exposed without a trustworthy identity.
*/}}
{{- define "arbetern.validate" -}}
{{- if .Values.subscriptions.enabled }}
{{- include "arbetern.subscriptions.validate" . }}
{{- end }}
{{- $env := .Values.env | default dict }}
{{- $owned := dict "TRUSTED_PROXY_CIDRS" "console.trustedProxyCIDRs" "TRUSTED_PROXY_SECRET" "console.proxySecret" "ACCESS_ADMINS" "access.admins" "PROJECTS_ENABLED" "projects.enabled" "S3_BACKEND_ARN" "state.s3.arn" "S3_VECTORS_INDEX_ARN" "state.vectors.indexArn" "EMBEDDING_MODEL" "state.vectors.embeddingModel" "EMBEDDING_DIMENSIONS" "state.vectors.dimensions" "GOMEMLIMIT" "goRuntime.goMemLimit" "GOGC" "goRuntime.goGC" "MODEL_PROVIDER" "models.provider" "MODELS" "models.lineup" "LOG_FORMAT" "logging.format" "LOG_LEVEL" "logging.level" }}
{{- range $name, $value := $env }}
{{- if or (hasKey $owned $name) (regexMatch "^(SESSIONS_|SUBSCRIPTIONS_|GATEWAY_|BROWSER_|DOWNLOAD_|PLANNER_|DESKTOP_|WORKFLOWS_GITOPS_|DASHBOARDS_GITOPS_|PROJECTS_GITOPS_|SKILLS_GITOPS_)" $name) }}
{{- fail (printf "env.%s is set by the chart from %s; set it there, not under env" $name (get $owned $name | default "its own block (sessions, sessions.browser, sessions.downloads, subscriptions, gateway, planner, desktop, workflows.gitops, dashboards.gitops, projects.gitops or skills.gitops)")) }}
{{- end }}
{{- end }}
{{- if not (has (toString .Values.logging.format) (list "json" "text")) }}
{{- fail (printf "logging.format %q must be json or text" (toString .Values.logging.format)) }}
{{- end }}
{{- if not (has (toString .Values.logging.level) (list "debug" "info" "warn" "error")) }}
{{- fail (printf "logging.level %q must be debug, info, warn or error" (toString .Values.logging.level)) }}
{{- end }}
{{- $browser := .Values.sessions.browser | default dict }}
{{- $login := $browser.login | default dict }}
{{- $signIn := 0 }}
{{- range $key := list "origin" "cognitoPool" "cognitoClient" "username" }}
{{- if get $login $key }}{{ $signIn = add1 $signIn }}{{ end }}
{{- end }}
{{- if index .Values.secretValues "browser-login-password" }}{{ $signIn = add1 $signIn }}{{ end }}
{{- if and (gt $signIn 0) (lt $signIn 5) }}
{{- fail "sessions.browser.login: origin, cognitoPool, cognitoClient and username go together with secretValues.browser-login-password; set all of them or none" }}
{{- end }}
{{- if and (gt $signIn 0) (not $browser.hosts) }}
{{- fail "sessions.browser.login needs sessions.browser.hosts, the hosts the browser may reach" }}
{{- end }}
{{- if and (index .Values.secretValues "download-credentials") (not (.Values.sessions.downloads | default dict).hosts) }}
{{- fail "secretValues.download-credentials needs sessions.downloads.hosts, which lists the hosts the credentials are for" }}
{{- end }}
{{- range $key, $_ := .Values.secretValues }}
{{- if hasPrefix "mcp-" $key }}
{{- if not (regexMatch "^mcp-[a-z0-9]+(-[a-z0-9]+)*$" $key) }}
{{- fail (printf "secretValues.%s: an MCP connector key is mcp- followed by lowercase letters, digits and single hyphens, and becomes the variable MCP_<NAME>" $key) }}
{{- end }}
{{- $name := include "arbetern.mcpEnvName" $key }}
{{- if hasKey $env $name }}
{{- fail (printf "env.%s is also set from secretValues.%s; keep one of the two" $name $key) }}
{{- end }}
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
{{- $selector := .Values.sessions.podSelector | default dict }}
{{- if not (or (eq (toString (get $selector "app.kubernetes.io/name")) "arbetern-session") (eq (toString (get $selector "app.kubernetes.io/component")) "session")) }}
{{- fail "sessions.podSelector must include app.kubernetes.io/name: arbetern-session or app.kubernetes.io/component: session when session pods share this release's namespace: helm-sessions admits those labels only on session pods, and the NetworkPolicy opens the gateway port by them" }}
{{- end }}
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
{{- $provider := include "arbetern.modelProvider" . }}
{{- if not (has $provider (list "anthropic" "databricks")) }}
{{- fail (printf "models.provider %q must be anthropic or databricks" $provider) }}
{{- end }}
{{- if eq $provider "databricks" }}
{{- range $key := list "databricks-host" "databricks-client-id" "databricks-client-secret" }}
{{- if not (get $.Values.secretValues $key) }}
{{- fail (printf "models.provider databricks signs model calls as the Databricks service principal: list secretValues.%s" $key) }}
{{- end }}
{{- end }}
{{- end }}
{{- if .Values.createSecret }}
{{- $required := list "slack-bot-token" "slack-app-token" }}
{{- if eq $provider "anthropic" }}
{{- $required = append $required "anthropic-api-key" }}
{{- end }}
{{- range $key := $required }}
{{- if not (get $.Values.secretValues $key) }}
{{- fail (printf "secretValues.%s is required when createSecret is true" $key) }}
{{- end }}
{{- end }}
{{- end }}
{{- if or .Values.ingress.enabled .Values.httpRoute.enabled (include "arbetern.oauth2Proxy.enabled" .) }}
{{- if not .Values.console.trustedProxyCIDRs }}
{{- fail "console.trustedProxyCIDRs is required when ingress, httpRoute or oauth2-proxy is enabled: list the address range the auth proxy connects from (for the bundled oauth2-proxy, the pod network). Without it every console request is anonymous and the console API answers 401." }}
{{- end }}
{{- end }}
{{- with .Values.console.proxySecret }}
{{- if not (regexMatch "^[!-~]{32,}$" (toString .)) }}
{{- fail "console.proxySecret must be 32 or more printable ASCII characters without spaces, for example: openssl rand -hex 32" }}
{{- end }}
{{- end }}
{{- if and (include "arbetern.oauth2Proxy.enabled" .) .Values.console.authProxy.bypass (not .Values.console.proxySecret) }}
{{- fail "console.authProxy.bypass routes the console around the bundled oauth2-proxy, but with oauth2-proxy enabled arbetern accepts identities only with the secret that proxy sends: disable oauth2-proxy, or set console.proxySecret and have your load balancer send it in X-Arbetern-Proxy-Secret" }}
{{- end }}
{{- if include "arbetern.oauth2Proxy.enabled" . }}
{{- $o := index .Values "oauth2-proxy" }}
{{- $alpha := $o.alphaConfig | default dict }}
{{- $data := $alpha.configData | default dict }}
{{- if not $alpha.enabled }}
{{- fail "oauth2-proxy.alphaConfig.enabled must be true: the proxy sends X-Auth-Request-Email to arbetern only through alphaConfig injectRequestHeaders" }}
{{- end }}
{{- if regexMatch "(?m)^\\s*(upstreams|upstream_timeout|set_xauthrequest|pass_user_headers|provider|client_id|client_secret)\\s*=" (toString (($o.config | default dict).configFile | default "")) }}
{{- fail "oauth2-proxy.config.configFile must not set upstreams, upstream_timeout, set_xauthrequest, pass_user_headers, provider, client_id or client_secret: they belong in oauth2-proxy.alphaConfig.configData; copy the configFile block from this chart's values.yaml and keep only your email_domains." }}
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
{{- $secretHeader := false }}
{{- range ($data.injectRequestHeaders | default list) }}
{{- $values := .values | default list }}
{{- if and (eq (toString .name) "X-Arbetern-Proxy-Secret") (not .preserveRequestValue) (eq (len $values) 1) }}
{{- if eq (toString (((first $values).secretSource | default dict).fromEnv)) "ARBETERN_PROXY_SECRET" }}
{{- $secretHeader = true }}
{{- end }}
{{- end }}
{{- end }}
{{- if not $secretHeader }}
{{- fail "oauth2-proxy.alphaConfig.configData.injectRequestHeaders must set X-Arbetern-Proxy-Secret from the environment (values: [{secretSource: {fromEnv: ARBETERN_PROXY_SECRET}}]) without preserveRequestValue: arbetern believes the identity headers only from requests that carry the proxy secret" }}
{{- end }}
{{- $secretEnv := false }}
{{- range ($o.extraEnv | default list) }}
{{- $ref := (.valueFrom | default dict).secretKeyRef | default dict }}
{{- if and (eq (toString .name) "ARBETERN_PROXY_SECRET") (eq (tpl (toString $ref.name) $) (include "arbetern.proxySecret.name" $)) (eq (toString $ref.key) "proxy-secret") }}
{{- $secretEnv = true }}
{{- end }}
{{- end }}
{{- if not $secretEnv }}
{{- fail (printf "oauth2-proxy.extraEnv must set ARBETERN_PROXY_SECRET from the Secret %s, key proxy-secret, as this chart's values.yaml does: it is the value the proxy sends in X-Arbetern-Proxy-Secret" (include "arbetern.proxySecret.name" .)) }}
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
{{- with .Values.crossplane }}
{{- if .enabled }}
{{- if not $.Values.serviceAccount.create }}
{{- fail "crossplane.enabled needs serviceAccount.create: the chart annotates its own service account with the role" }}
{{- end }}
{{- if hasKey ($.Values.serviceAccount.annotations | default dict) "eks.amazonaws.com/role-arn" }}
{{- fail "serviceAccount.annotations sets eks.amazonaws.com/role-arn, but crossplane.enabled creates the role and sets that annotation itself: keep one" }}
{{- end }}
{{- if not (regexMatch "^[0-9]{12}$" (toString .accountId)) }}
{{- fail "crossplane.accountId must be the quoted 12-digit AWS account ID" }}
{{- end }}
{{- if or (not .oidcProvider) (hasPrefix "https://" (toString .oidcProvider)) }}
{{- fail "crossplane.oidcProvider is required: the cluster's IRSA OIDC issuer without https://" }}
{{- end }}
{{- if or (not .roleName) (gt (len (toString .roleName)) 64) }}
{{- fail "crossplane.roleName is required and at most 64 characters long" }}
{{- end }}
{{- if not (regexMatch "^/([^/]+/)*$" (toString .rolePath)) }}
{{- fail "crossplane.rolePath must start and end with /" }}
{{- end }}
{{- end }}
{{- if and .bucket.enabled .bucket.lifecycleOnly }}
{{- fail "crossplane.bucket.enabled writes the lifecycle rules too: set it or crossplane.bucket.lifecycleOnly, not both" }}
{{- end }}
{{- if or .bucket.enabled .bucket.lifecycleOnly }}
{{- if not (include "arbetern.state.location" $ | fromJson).bucket }}
{{- fail "crossplane.bucket needs state.s3.arn to name a bucket: that is the bucket it manages" }}
{{- end }}
{{- if not (regexMatch "^[a-z]{2}(-[a-z]+)+-[0-9]+$" (toString .bucket.region)) }}
{{- fail "crossplane.bucket.region is required: the region of the state bucket, such as eu-central-1" }}
{{- end }}
{{- range $name, $days := .bucket.retention }}
{{- if and (ne (toString $days) "") (not (regexMatch "^[1-9][0-9]*$" (toString $days))) }}
{{- fail (printf "crossplane.bucket.retention.%s must be a whole number of days, 1 or more, or empty to keep the objects" $name) }}
{{- end }}
{{- end }}
{{- range $name := list "noncurrentVersions" "incompleteUploads" }}
{{- if eq (toString (get $.Values.crossplane.bucket.retention $name)) "" }}
{{- fail (printf "crossplane.bucket.retention.%s cannot be empty: old versions and unfinished uploads are no state of arbetern and would be kept for good" $name) }}
{{- end }}
{{- end }}
{{- end }}
{{- if and .bucket.enabled .bucket.logging.targetPrefix (not .bucket.logging.targetBucket) }}
{{- fail "crossplane.bucket.logging.targetPrefix needs crossplane.bucket.logging.targetBucket" }}
{{- end }}
{{- if .vectors.enabled }}
{{- $index := include "arbetern.state.vectorIndex" $ | fromJson }}
{{- if not $index.ok }}
{{- fail "crossplane.vectors.enabled needs state.vectors.indexArn as arn:aws:s3vectors:<region>:<account>:bucket/<vector-bucket>/index/<index>: that is the bucket and the index it manages" }}
{{- end }}
{{- end }}
{{- end }}
{{- with .Values.sessions.attachments }}
{{- if not (regexMatch "^[0-9]+$" (toString .maxSizeMB)) }}
{{- fail "sessions.attachments.maxSizeMB must be a whole number of megabytes; 0 turns attachments off" }}
{{- end }}
{{- if not (regexMatch "^[1-9][0-9]*$" (toString .retentionDays)) }}
{{- fail "sessions.attachments.retentionDays must be a whole number of days, 1 or more" }}
{{- end }}
{{- end }}
{{- end }}
