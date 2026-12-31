{{/*
Common labels
*/}}
{{- define "traefik-log-dashboard.labels" -}}
app.kubernetes.io/part-of: traefik-log-dashboard
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version | replace "+" "_" }}
{{- end }}

{{- define "traefik-log-dashboard.agent.labels" -}}
{{ include "traefik-log-dashboard.labels" . }}
app.kubernetes.io/name: agent
app.kubernetes.io/component: backend
{{- end }}

{{- define "traefik-log-dashboard.agent.selectorLabels" -}}
app.kubernetes.io/name: agent
{{- end }}

{{- define "traefik-log-dashboard.dashboard.labels" -}}
{{ include "traefik-log-dashboard.labels" . }}
app.kubernetes.io/name: dashboard
app.kubernetes.io/component: frontend
{{- end }}

{{- define "traefik-log-dashboard.dashboard.selectorLabels" -}}
app.kubernetes.io/name: dashboard
{{- end }}

{{/*
The image reference for one component: repository@digest when a digest is
set, otherwise repository:tag with the tag defaulting to the appVersion.
latest is refused here as well as by the schema.
Call with (dict "image" .Values.agent.image "root" $).
*/}}
{{- define "traefik-log-dashboard.image" -}}
{{- $tag := default .root.Chart.AppVersion .image.tag | toString -}}
{{- if eq $tag "latest" -}}
{{- fail (printf "%s: the tag latest is not allowed; set a release such as %s, or a digest" .image.repository .root.Chart.AppVersion) -}}
{{- end -}}
{{- if .image.digest -}}
{{- printf "%s@%s" .image.repository .image.digest -}}
{{- else -}}
{{- printf "%s:%s" .image.repository $tag -}}
{{- end -}}
{{- end }}

{{/*
GOMEMLIMIT for one component: goMemLimit when set, otherwise 90 percent of
the memory limit when it is given in Mi or Gi.
Call with (dict "goMemLimit" .Values.agent.goMemLimit "resources" .Values.agent.resources).
*/}}
{{- define "traefik-log-dashboard.goMemLimit" -}}
{{- if .goMemLimit -}}
{{- .goMemLimit -}}
{{- else -}}
{{- $limit := "" -}}
{{- with .resources -}}{{- with .limits -}}{{- $limit = toString (default "" .memory) -}}{{- end -}}{{- end -}}
{{- if regexMatch "^[0-9]+Mi$" $limit -}}
{{- printf "%dMiB" (div (mul (trimSuffix "Mi" $limit | atoi) 9) 10) -}}
{{- else if regexMatch "^[0-9]+Gi$" $limit -}}
{{- printf "%dMiB" (div (mul (trimSuffix "Gi" $limit | atoi) 9216) 10) -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
The Secret and key that hold the agent token. auth-secret.yaml makes
traefik-dashboard-auth from auth.token when no existing Secret is named.
*/}}
{{- define "traefik-log-dashboard.authSecret" -}}
{{- default "traefik-dashboard-auth" .Values.auth.existingSecret -}}
{{- end }}

{{- define "traefik-log-dashboard.authSecretKey" -}}
{{- if .Values.auth.existingSecret -}}{{ .Values.auth.existingSecretKey }}{{- else -}}auth-token{{- end -}}
{{- end }}

{{/*
Locked-down container settings, shared by every container.
*/}}
{{- define "traefik-log-dashboard.containerSecurityContext" -}}
runAsNonRoot: true
readOnlyRootFilesystem: true
allowPrivilegeEscalation: false
capabilities:
  drop: [ALL]
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "traefik-log-dashboard.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: {{ .runAsUser }}
runAsGroup: {{ .runAsGroup }}
fsGroup: {{ .fsGroup }}
fsGroupChangePolicy: {{ .fsGroupChangePolicy }}
seccompProfile:
  type: RuntimeDefault
{{- end }}
