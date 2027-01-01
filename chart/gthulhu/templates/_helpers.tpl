{{/*
Expand the name of the chart.
*/}}
{{- define "gthulhu.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "gthulhu.fullname" -}}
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
{{- define "gthulhu.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "gthulhu.labels" -}}
helm.sh/chart: {{ include "gthulhu.chart" . }}
{{ include "gthulhu.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "gthulhu.selectorLabels" -}}
app.kubernetes.io/name: {{ include "gthulhu.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Create the name of the service account to use
*/}}
{{- define "gthulhu.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "gthulhu.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
MongoDB host for connection string (referencing subchart)
*/}}
{{- define "gthulhu.mongodbHost" -}}
{{ .Release.Name }}-mongodb-0.{{ .Release.Name }}-mongodb.{{ .Release.Namespace }}.svc.cluster.local
{{- end }}

{{/*
MongoDB auth secret name (referencing subchart)
*/}}
{{- define "gthulhu.mongodbAuthSecretName" -}}
{{- if .Values.mongodb.auth.existingSecret }}
{{- .Values.mongodb.auth.existingSecret }}
{{- else }}
{{- printf "%s-mongodb-auth" .Release.Name }}
{{- end }}
{{- end }}

{{/*
mTLS Secret name — returns existingSecret if set, otherwise the chart-managed name.
*/}}
{{- define "gthulhu.mtlsSecretName" -}}
{{- if .Values.mtls.existingSecret }}
{{- .Values.mtls.existingSecret }}
{{- else }}
{{- printf "%s-mtls-certs" (include "gthulhu.fullname" .) }}
{{- end }}
{{- end }}

{{/*
The scheduler's config.yaml.
*/}}
{{- define "gthulhu.schedulerConfig" -}}
# Gthulhu Scheduler Configuration
# This configuration file allows you to adjust scheduler parameters before eBPF program loading
monitor:
  enabled: {{ .Values.monitoring.enabled }}
  bpf_object_path: {{ .Values.scheduler.monitor.bpfObjectPath | quote }}
  collection_interval_sec: {{ .Values.scheduler.monitor.collectionIntervalSec }}
  monitor_all: {{ .Values.scheduler.monitor.monitorAll }}
  stream_events: {{ .Values.scheduler.monitor.streamEvents }}
  prometheus_port: {{ .Values.scheduler.monitor.prometheusPort }}
  enable_crd_watcher: {{ .Values.scheduler.monitor.enableCRDWatcher }}
  kubeconfig_path: {{ .Values.scheduler.monitor.kubeConfigPath | quote }}
scheduler:
  # Default time slice in nanoseconds (default: 5000000 = 5ms)
  slice_ns_default: {{ int64 .Values.scheduler.scheduling.sliceNsDefault }}
   
  # Minimum time slice in nanoseconds (default: 500000 = 0.5ms)
  slice_ns_min: {{ int64 .Values.scheduler.scheduling.sliceNsMin }}

  # Mode could be: none, simple, gthulhu, scx
  mode: {{ ternary .Values.scheduler.scheduling.mode "none" .Values.scheduler.scheduling.enabled | quote }}
  kernel_mode: {{ .Values.scheduler.scheduling.kernelMode }} # experimental feature
  max_time_watchdog: {{ .Values.scheduler.scheduling.maxTimeWatchdog }}
api:
  enabled: {{ .Values.scheduler.sidecar.enabled }}
  auth_enabled: true
  url: {{ ternary "https" "http" .Values.mtls.enabled }}://localhost:{{ .Values.scheduler.sidecar.port }}
  interval: 5
  private_key_path: /etc/gthulhu-auth/scheduler.key
  {{- if .Values.mtls.enabled }}
  mtls:
    enable: true
    {{- if not .Values.mtls.existingSecret }}
    cert_pem: |
      {{- .Values.mtls.manager.cert | nindent 6 }}
    key_pem: |
      {{- .Values.mtls.manager.key | nindent 6 }}
    ca_pem: |
      {{- .Values.mtls.ca.cert | nindent 6 }}
    {{- end }}
  {{- end }}
debug: false
early_processing: false
builtin_idle: false
{{- end }}

{{/*
Name of the object that holds the scheduler's config.yaml. The object is immutable, so the name
changes with its content.
*/}}
{{- define "gthulhu.schedulerConfigName" -}}
{{- printf "%s-scheduler-config-%s" (include "gthulhu.fullname" .) (include "gthulhu.schedulerConfig" . | sha256sum | trunc 8) }}
{{- end }}

{{/*
Stops an upgrade that carries over the previous release's defaults: it would keep images that don't
support this chart's credentials.
*/}}
{{- define "gthulhu.validateUpgrade" -}}
{{- $upgradeHelp := "Helm kept the values of the previous release, including its images. Upgrade without --reuse-values, or with --reset-then-reuse-values (Helm 3.14 or newer). See UPGRADING.md." }}
{{- if not (and (kindIs "map" .Values.auth) (hasKey (.Values.auth | default dict) "admin")) }}
{{- fail (printf "values.auth is missing. %s" $upgradeHelp) }}
{{- end }}
{{- range $image := list .Values.scheduler.image .Values.scheduler.sidecar.image .Values.manager.image }}
{{- $tag := toString $image.tag }}
{{- if and (hasPrefix "ghcr.io/gthulhu/" $image.repository) (regexMatch "^v?[0-9]+\\.[0-9]+(\\.[0-9]+)?$" $tag) }}
{{- if semverCompare "<=2.1.0" $tag }}
{{- fail (printf "%s:%s is too old for this chart, which needs images newer than 2.1.0. If you didn't set this tag: %s" $image.repository $tag $upgradeHelp) }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Names of the Secrets with the Manager's and the nodes' credentials, see auth-secrets.yaml.
*/}}
{{- define "gthulhu.managerAuthSecretName" -}}
{{- include "gthulhu.validateUpgrade" . }}
{{- .Values.auth.manager.existingSecret | default (printf "%s-manager-auth" (include "gthulhu.fullname" .)) }}
{{- end }}
{{- define "gthulhu.nodeAuthSecretName" -}}
{{- include "gthulhu.validateUpgrade" . }}
{{- .Values.auth.node.existingSecret | default (printf "%s-node-auth" (include "gthulhu.fullname" .)) }}
{{- end }}
