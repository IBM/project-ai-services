Day N:

{{- if eq .REDACT_STATUS "running" }}

- Redact is available at {{ .UI_URL }}.
{{- else }}

- Redact is unavailable. Make sure the 'redact-app' pod is running.
{{- end }}
{{- if eq .KEYCLOAK_STATUS "running" }}

- Sign-in (Keycloak) is running.
{{- else }}

- Sign-in (Keycloak) is unavailable, so no one can sign in. Make sure the 'redact-app' pod is running.
{{- end }}
{{- if and (eq .MINER_STATUS "running") (eq .AI_STATUS "running") (eq .MINER_LINK_STATUS "running") }}

- AI suggestions are available (Privacy Miner and Extract AI are running, and Redact is connected to Privacy Miner). Privacy Miner is at {{ .UI_URL }}/miner.
{{- else }}

- AI suggestions are unavailable. Make sure the 'redact-miner', 'redact-extract-privacy' and 'redact-minersetup' pods are running.
{{- end }}
{{- if ne .LAYOUT_STATUS "running" }}

- Document processing is unavailable: every document needs the 'redact-layout' pod, which is not running.
{{- end }}
{{- if ne .OCR_STATUS "running" }}

- OCR is unavailable, so scanned documents can't be read. Make sure the 'redact-ocr' pod is running.
{{- end }}
{{- if ne .GOTENBERG_STATUS "running" }}

- Office documents can't be converted. Make sure the 'redact-gotenberg' pod is running.
{{- end }}
