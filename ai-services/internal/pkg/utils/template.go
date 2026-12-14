package utils

import (
	"bytes"
	"encoding/json"
	"fmt"
	"text/template"
)

// TemplateFuncs returns the functions available to the Podman service and component templates.
//
//   - quote renders a value as a double-quoted YAML scalar, so a value that contains quotes,
//     line breaks or ": " is always read back as that same single string. It matches the
//     `quote` function the OpenShift (Helm) templates already use.
func TemplateFuncs() template.FuncMap {
	return template.FuncMap{
		"quote": quote,
	}
}

// quote returns v as a double-quoted scalar. JSON string escapes are valid in a YAML
// double-quoted scalar, so the JSON encoding is reused. A nil value renders as "".
func quote(v any) (string, error) {
	if v == nil {
		return `""`, nil
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fmt.Sprint(v)); err != nil {
		return "", fmt.Errorf("failed to quote value: %w", err)
	}

	// Encode appends a newline.
	return string(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}
