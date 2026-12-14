package validators

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/assets"
)

// TestRedactSchema_RejectsParamsItDoesNotDeclare checks that a parameter the form does not
// declare is refused instead of silently replacing a default from values.yaml.
func TestRedactSchema_RejectsParamsItDoesNotDeclare(t *testing.T) {
	raw, err := assets.CatalogFS.ReadFile("services/redact/podman/values.schema.json")
	require.NoError(t, err)

	var schema map[string]any
	require.NoError(t, json.Unmarshal(raw, &schema))

	valid := func() map[string]any {
		return map[string]any{
			"redact": map[string]any{
				"instanceName":  "acme",
				"domain":        "ai.example.com",
				"adminEmail":    "admin@example.com",
				"adminPassword": "a-long-password-1",
			},
			"miner":   map[string]any{"minerAdminPassword": "another-long-pass-1"},
			"license": map[string]any{"acceptTerms": true},
		}
	}

	require.NoError(t, ValidateParams(valid(), schema, "redact"))

	for name, mutate := range map[string]func(map[string]any){
		"top-level key":      func(p map[string]any) { p["keycloak"] = map[string]any{"heap": "-Xmx1g"} },
		"key under redact":   func(p map[string]any) { p["redact"].(map[string]any)["heap"] = "-Xmx1g" },
		"key under miner":    func(p map[string]any) { p["miner"].(map[string]any)["maxMem"] = "64G" },
		"key under license":  func(p map[string]any) { p["license"].(map[string]any)["extra"] = "x" },
		"key under callHome": func(p map[string]any) { p["callHome"] = map[string]any{"orgId": "x"} },
	} {
		t.Run(name, func(t *testing.T) {
			p := valid()
			mutate(p)

			assert.Error(t, ValidateParams(p, schema, "redact"))
		})
	}
}
