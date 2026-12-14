{{- define "k8smatic.labels" -}}
app.kubernetes.io/name: k8smatic
app.kubernetes.io/managed-by: k8smatic
{{- end -}}


{{/* The image: as given, or the release's own when the chart is published. */}}
{{- define "k8smatic.image" -}}
{{- if .Values.image -}}
{{- .Values.image -}}
{{- else if .Chart.AppVersion -}}
{{- printf "ghcr.io/jgermade/k8smatic:%s" .Chart.AppVersion -}}
{{- else -}}
{{- fail "image is required" -}}
{{- end -}}
{{- end -}}

{{/* The public URL: as given, the domain over HTTPS, or the SSH tunnel. */}}
{{- define "k8smatic.baseURL" -}}
{{- if .Values.baseURL -}}
{{- .Values.baseURL -}}
{{- else if .Values.domain -}}
{{- printf "https://%s" .Values.domain -}}
{{- else -}}
http://localhost:7988
{{- end -}}
{{- end -}}
