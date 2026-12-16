package validators

import (
	"encoding/json"
	"io/fs"
	"path"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/assets"
)

// TestCatalogSchemas_RejectUndeclaredParams checks that every shipped params schema closes each
// object it declares, so a parameter the form does not declare is refused instead of silently
// replacing a default from values.yaml.
func TestCatalogSchemas_RejectUndeclaredParams(t *testing.T) {
	var schemaFiles []string

	err := fs.WalkDir(assets.CatalogFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && path.Base(p) == "values.schema.json" {
			schemaFiles = append(schemaFiles, p)
		}

		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, schemaFiles)

	for _, file := range schemaFiles {
		t.Run(file, func(t *testing.T) {
			raw, err := assets.CatalogFS.ReadFile(file)
			require.NoError(t, err)

			var schema map[string]any
			require.NoError(t, json.Unmarshal(raw, &schema))

			assertObjectsClosed(t, schema, "#")
		})
	}
}

// assertObjectsClosed walks the schema and requires additionalProperties: false on every
// object node that declares properties.
func assertObjectsClosed(t *testing.T, node any, ptr string) {
	t.Helper()

	switch n := node.(type) {
	case map[string]any:
		if _, ok := n["properties"]; ok {
			assert.Equal(t, false, n["additionalProperties"], "%s must set additionalProperties to false", ptr)
		}
		for k, v := range n {
			assertObjectsClosed(t, v, ptr+"/"+k)
		}
	case []any:
		for i, v := range n {
			assertObjectsClosed(t, v, ptr+"/"+strconv.Itoa(i))
		}
	}
}
