package bundlemetadata_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertValidationError is a helper that asserts err is a *validators.ValidationError
// with the given HTTP code and, when msgContains is non-empty, checks the message.
func assertValidationError(t *testing.T, err error, code int, msgContains string) {
	t.Helper()
	var valErr *validators.ValidationError
	require.ErrorAs(t, err, &valErr)
	assert.Equal(t, code, valErr.Code)
	if msgContains != "" {
		assert.Contains(t, valErr.Message, msgContains)
	}
}

// boolPtr returns a pointer to the given bool — used to set the Standalone field.
func boolPtr(b bool) *bool { return &b }

// validService returns a ServiceMetadataYAML with all required fields populated.
func validService() *bundlemetadata.ServiceMetadataYAML {
	st := true
	return &bundlemetadata.ServiceMetadataYAML{
		ID:          "my-svc",
		Type:        bundlemetadata.CatalogTypeService,
		Name:        "My Service",
		Description: "A service",
		Version:     "1.0.0",
		Standalone:  &st,
		About:       []any{"section"},
	}
}

// validComponent returns a ComponentMetadataYAML with all required fields populated.
func validComponent() *bundlemetadata.ComponentMetadataYAML {
	return &bundlemetadata.ComponentMetadataYAML{
		ID:            "my-prov",
		Type:          bundlemetadata.CatalogTypeComponent,
		Name:          "My Provider",
		Description:   "A component",
		Version:       "2.0.0",
		ComponentType: types.ComponentType{ID: "llm"},
	}
}

// serviceYAML serialises a ServiceMetadataYAML to a YAML byte slice for
// round-trip tests via ParseRootMetadata.
func serviceYAML(m *bundlemetadata.ServiceMetadataYAML) []byte {
	standalone := "false"
	if m.Standalone != nil && *m.Standalone {
		standalone = "true"
	}
	about := ""
	if len(m.About) > 0 {
		about = "\nabout:\n  - section"
	}
	return []byte("id: " + m.ID + "\ntype: " + m.Type + "\nname: " + m.Name +
		"\ndescription: " + m.Description + "\nversion: " + m.Version +
		"\nstandalone: " + standalone + about + "\n")
}

// componentYAML serialises a ComponentMetadataYAML to a YAML byte slice for
// round-trip tests via ParseRootMetadata.
func componentYAML(m *bundlemetadata.ComponentMetadataYAML) []byte {
	return []byte("id: " + m.ID + "\ntype: " + m.Type + "\nname: " + m.Name +
		"\ndescription: " + m.Description + "\nversion: " + m.Version +
		"\ncomponent_type: " + m.ComponentType.ID + "\n")
}

// -----------------------------------------------------------------------
// Happy paths
// -----------------------------------------------------------------------

func TestParseRootMetadata_ServiceValid(t *testing.T) {
	result, err := bundlemetadata.ParseRootMetadata(serviceYAML(validService()))
	require.NoError(t, err)
	_, ok := result.(*bundlemetadata.ServiceMetadataYAML)
	assert.True(t, ok, "expected *ServiceMetadataYAML")
}

func TestParseRootMetadata_ComponentValid(t *testing.T) {
	result, err := bundlemetadata.ParseRootMetadata(componentYAML(validComponent()))
	require.NoError(t, err)
	_, ok := result.(*bundlemetadata.ComponentMetadataYAML)
	assert.True(t, ok, "expected *ComponentMetadataYAML")
}

func TestParseRootMetadata_ServiceWithModels(t *testing.T) {
	yamlData := []byte(`
id: my-service
type: service
name: My Service
description: Description
version: 1.0.0
standalone: true
dependencies:
  - id: llm
models:
  - componentType: llm
    providers:
      - id: vllm-spyre
        recommendations:
          - model: ibm-granite/granite-4.1-8b-fp8
            profile: compact-4k
about:
  - section
`)
	result, err := bundlemetadata.ParseRootMetadata(yamlData)
	require.NoError(t, err)
	sm, ok := result.(*bundlemetadata.ServiceMetadataYAML)
	require.True(t, ok)
	assert.Len(t, sm.Models, 1)
	assert.Equal(t, "llm", sm.Models[0].ComponentType)
	assert.Equal(t, "vllm-spyre", sm.Models[0].Providers[0].ProviderID)
	assert.Equal(t, "ibm-granite/granite-4.1-8b-fp8", sm.Models[0].Providers[0].Recommendations[0].Model)
	assert.Equal(t, "compact-4k", sm.Models[0].Providers[0].Recommendations[0].Profile)
}

const modelComponentYAMLFmt = `
id: vllm-custom
type: component
version: "1.0.0"
name: "Custom vLLM"
description: "Custom vLLM Provider"
%s
category: %s
litellm:
  provider: hosted_vllm
  model_mode: chat
  api_base_path: "/v1"
%s`

func TestParseRootMetadata_ComponentWithCategoryAndLiteLLM(t *testing.T) {
	yamlData := []byte(fmt.Sprintf(modelComponentYAMLFmt, "component_type: llm", "models", "default: false\n"))
	result, err := bundlemetadata.ParseRootMetadata(yamlData)
	require.NoError(t, err)
	cm, ok := result.(*bundlemetadata.ComponentMetadataYAML)
	require.True(t, ok)
	assert.Equal(t, "llm", cm.ComponentType.ID)
	assert.Equal(t, "models", cm.Category)
	require.NotNil(t, cm.LiteLLM)
	assert.Equal(t, "hosted_vllm", cm.LiteLLM.Provider)
	assert.Equal(t, "chat", cm.LiteLLM.ModelMode)
	assert.Equal(t, "/v1", cm.LiteLLM.APIBasePath)
	assert.False(t, cm.Default)
}

// Components are not limited to model types: any component type and category is accepted.
func TestParseRootMetadata_NonModelComponentAccepted(t *testing.T) {
	for _, tc := range []struct{ name, componentType, category string }{
		{"infrastructure type, custom category", "component_type: vector_store", "storage"},
		{"user-defined type", "component_type: my_new_type", "custom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := bundlemetadata.ParseRootMetadata([]byte(fmt.Sprintf(modelComponentYAMLFmt, tc.componentType, tc.category, "")))
			require.NoError(t, err)
			cm, ok := res.(*bundlemetadata.ComponentMetadataYAML)
			require.True(t, ok)
			assert.Equal(t, tc.category, cm.Category)
		})
	}
}

func TestParseRootMetadata_ComponentPlatformFieldsRejected(t *testing.T) {
	tests := []struct {
		name          string
		componentType string
		category      string
		extra         string
		wantMsg       string
	}{
		{"default true", "component_type: llm", "models", "default: true\n", "'default' must not be set to true"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := bundlemetadata.ParseRootMetadata([]byte(fmt.Sprintf(modelComponentYAMLFmt, tc.componentType, tc.category, tc.extra)))
			assertValidationError(t, err, http.StatusUnprocessableEntity, tc.wantMsg)
		})
	}
}

func TestParseRootMetadata_ServiceStandaloneFalse(t *testing.T) {
	// standalone: false is a valid value — the pointer must be non-nil.
	m := validService()
	m.Standalone = boolPtr(false)
	_, err := bundlemetadata.ParseRootMetadata(serviceYAML(m))
	require.NoError(t, err)
}

// -----------------------------------------------------------------------
// Common required fields
// -----------------------------------------------------------------------

func TestParseRootMetadata_MissingID(t *testing.T) {
	m := validService()
	m.ID = ""
	_, err := bundlemetadata.ParseRootMetadata(serviceYAML(m))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'id' is required")
}

func TestParseRootMetadata_MissingType(t *testing.T) {
	_, err := bundlemetadata.ParseRootMetadata([]byte("id: svc\nname: n\ndescription: d\nversion: 1.0.0\n"))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'type' is required")
}

func TestParseRootMetadata_MissingVersion(t *testing.T) {
	m := validService()
	m.Version = ""
	_, err := bundlemetadata.ParseRootMetadata(serviceYAML(m))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'version' is required")
}

func TestParseRootMetadata_MissingName(t *testing.T) {
	m := validService()
	m.Name = ""
	_, err := bundlemetadata.ParseRootMetadata(serviceYAML(m))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'name' is required")
}

func TestParseRootMetadata_BlankName(t *testing.T) {
	_, err := bundlemetadata.ParseRootMetadata([]byte("id: svc\ntype: service\nname: \"   \"\ndescription: d\nversion: 1.0.0\nstandalone: true\nabout:\n  - s\n"))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'name' is required")
}

func TestParseRootMetadata_MissingDescription(t *testing.T) {
	m := validService()
	m.Description = ""
	_, err := bundlemetadata.ParseRootMetadata(serviceYAML(m))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'description' is required")
}

func TestParseRootMetadata_BlankDescription(t *testing.T) {
	_, err := bundlemetadata.ParseRootMetadata([]byte("id: svc\ntype: service\nname: n\ndescription: \"   \"\nversion: 1.0.0\nstandalone: true\nabout:\n  - s\n"))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'description' is required")
}

// -----------------------------------------------------------------------
// id / version are used as an on-disk directory name: only a single path element is accepted
// -----------------------------------------------------------------------

func TestParseRootMetadata_IDAndVersionAreSafePathElements(t *testing.T) {
	const tail = "\nname: n\ndescription: d\nstandalone: true\nabout:\n  - s\n"

	bad := map[string]string{
		"id with parent dirs":          "id: ../../../../tmp/dir\ntype: service\nversion: 1.0.0" + tail,
		"id quoted with parent dirs":   "id: \"../../../\"\ntype: service\nversion: 1.0.0" + tail,
		"id with a slash":              "id: a/b\ntype: service\nversion: 1.0.0" + tail,
		"id with a backslash":          "id: 'a\\b'\ntype: service\nversion: 1.0.0" + tail,
		"id is dot-dot":                "id: ..\ntype: service\nversion: 1.0.0" + tail,
		"id starts with a dot":         "id: .hidden\ntype: service\nversion: 1.0.0" + tail,
		"id with a space":              "id: 'my svc'\ntype: service\nversion: 1.0.0" + tail,
		"id with a newline":            "id: \"a\\nb\"\ntype: service\nversion: 1.0.0" + tail,
		"id too long":                  "id: " + strings.Repeat("a", 65) + "\ntype: service\nversion: 1.0.0" + tail,
		"version with parent dirs":     "id: ok\ntype: service\nversion: ../../../../tmp/dir" + tail,
		"version with a slash":         "id: ok\ntype: service\nversion: x/../tmp/target" + tail,
		"version is dot-dot":           "id: ok\ntype: service\nversion: ..\n" + strings.TrimPrefix(tail, "\n"),
		"version with a space":         "id: ok\ntype: service\nversion: '1 0'" + tail,
		"version too long":             "id: ok\ntype: service\nversion: " + strings.Repeat("1", 65) + tail,
		"component id with parent dir": "id: ../x\ntype: component\ncomponent_type: llm\nversion: 1.0.0\nname: n\ndescription: d\n",
		"component version with slash": "id: ok\ntype: component\ncomponent_type: llm\nversion: 1/2\nname: n\ndescription: d\n",
	}
	for name, doc := range bad {
		t.Run("rejects "+name, func(t *testing.T) {
			_, err := bundlemetadata.ParseRootMetadata([]byte(doc))
			assertValidationError(t, err, http.StatusUnprocessableEntity, "is invalid")
		})
	}

	// Ids and versions used by the shipped bundles and documented examples must keep working.
	good := map[string]string{
		"hyphenated id":         "id: my-service\ntype: service\nversion: 1.0.0" + tail,
		"underscore id":         "id: db2_for_i\ntype: service\nversion: 1.0.0" + tail,
		"double hyphen id":      "id: llm--my-provider\ntype: service\nversion: 2.1.0" + tail,
		"digits and dots id":    "id: svc.v2\ntype: service\nversion: 1.0.2" + tail,
		"prerelease version":    "id: ok\ntype: service\nversion: 1.0.0-rc.1" + tail,
		"build metadata":        "id: ok\ntype: service\nversion: 1.0.0+build.5" + tail,
		"numeric version":       "id: ok\ntype: service\nversion: 0.0.1" + tail,
		"id at max length":      "id: " + strings.Repeat("a", 64) + "\ntype: service\nversion: 1.0.0" + tail,
		"version at max length": "id: ok\ntype: service\nversion: " + strings.Repeat("1", 64) + tail,
	}
	for name, doc := range good {
		t.Run("accepts "+name, func(t *testing.T) {
			_, err := bundlemetadata.ParseRootMetadata([]byte(doc))
			require.NoError(t, err)
		})
	}
}

// -----------------------------------------------------------------------
// Service-specific
// -----------------------------------------------------------------------

func TestParseRootMetadata_ServiceMissingStandalone(t *testing.T) {
	_, err := bundlemetadata.ParseRootMetadata([]byte("id: svc\ntype: service\nname: n\ndescription: d\nversion: 1.0.0\nabout:\n  - s\n"))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'standalone' is required for type=service")
}

func TestParseRootMetadata_ServiceMissingAbout(t *testing.T) {
	_, err := bundlemetadata.ParseRootMetadata([]byte("id: svc\ntype: service\nname: n\ndescription: d\nversion: 1.0.0\nstandalone: true\n"))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'about' is required for type=service")
}

func TestParseRootMetadata_ServiceEmptyAbout(t *testing.T) {
	_, err := bundlemetadata.ParseRootMetadata([]byte("id: svc\ntype: service\nname: n\ndescription: d\nversion: 1.0.0\nstandalone: true\nabout: []\n"))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'about' is required for type=service")
}

// -----------------------------------------------------------------------
// Component-specific
// -----------------------------------------------------------------------

func TestParseRootMetadata_ComponentMissingComponentType(t *testing.T) {
	m := validComponent()
	m.ComponentType = types.ComponentType{}
	_, err := bundlemetadata.ParseRootMetadata(componentYAML(m))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'component_type' is required for type=component")
}

// -----------------------------------------------------------------------
// Unknown type
// -----------------------------------------------------------------------

func TestParseRootMetadata_UnknownType(t *testing.T) {
	_, err := bundlemetadata.ParseRootMetadata([]byte("id: x\ntype: architecture\nname: n\ndescription: d\nversion: 1.0.0\n"))
	assertValidationError(t, err, http.StatusUnprocessableEntity, "unsupported type")
}

// -----------------------------------------------------------------------
// certified_by "IBM" rejection (case-insensitive)
// -----------------------------------------------------------------------

func TestParseRootMetadata_CertifiedBy(t *testing.T) {
	const (
		svcBase  = "id: svc\ntype: service\nname: n\ndescription: d\nversion: 1.0.0\nstandalone: true\nabout:\n  - s\n"
		compBase = "id: prov\ntype: component\nname: n\ndescription: d\nversion: 1.0.0\ncomponent_type: llm\n"
	)

	tests := []struct {
		name        string
		yaml        string
		wantErrCode int    // 0 = no error expected
		wantErrMsg  string // substring; empty = not checked
	}{
		// service — rejected
		{name: "service/IBM upper", yaml: svcBase + "certified_by: IBM\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "'certified_by' must not be \"IBM\""},
		{name: "service/ibm lower", yaml: svcBase + "certified_by: ibm\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "'certified_by' must not be \"IBM\""},
		{name: "service/Ibm mixed", yaml: svcBase + "certified_by: Ibm\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "'certified_by' must not be \"IBM\""},
		{name: "service/padded IBM", yaml: svcBase + "certified_by: \" IBM \"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "must not be \"IBM\""},
		{name: "service/full-width IBM", yaml: svcBase + "certified_by: \"ＩＢＭ\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "must not be \"IBM\""},
		{name: "service/spaced I B M", yaml: svcBase + "certified_by: I B M\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "must not be \"IBM\""},
		{name: "service/dotted I.B.M", yaml: svcBase + "certified_by: I.B.M\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "must not be \"IBM\""},
		{name: "service/zero-width space", yaml: svcBase + "certified_by: \"IBM\\u200B\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "unsupported character"},
		{name: "service/bidi override", yaml: svcBase + "certified_by: \"\\u202EMBI\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "unsupported character"},
		{name: "service/newline", yaml: svcBase + "certified_by: \"Acme\\nCorp\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "unsupported character"},
		{name: "service/disallowed symbol", yaml: svcBase + "certified_by: Acme/Corp\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "unsupported character"},
		{name: "service/too long", yaml: svcBase + "certified_by: " + strings.Repeat("a", 65) + "\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "must not exceed 64 characters"},
		{name: "service/trailing space", yaml: svcBase + "certified_by: \"Acme Corp \"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "leading, trailing or repeated spaces"},
		{name: "service/repeated and trailing spaces", yaml: svcBase + "certified_by: \"Acme  Corp \"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "leading, trailing or repeated spaces"},
		{name: "service/leading space", yaml: svcBase + "certified_by: \" Acme Corp\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "leading, trailing or repeated spaces"},
		{name: "service/full-width letters", yaml: svcBase + "certified_by: \"Ａcme\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "compatibility characters"},
		{name: "service/non-breaking space", yaml: svcBase + "certified_by: \"Acme\\u00A0Corp\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "unsupported character"},
		// service — allowed
		{name: "service/max length", yaml: svcBase + "certified_by: " + strings.Repeat("a", 64) + "\n"},
		{name: "service/unicode name", yaml: svcBase + "certified_by: Müller & Söhne (EU)\n"},
		{name: "service/empty (absent)", yaml: svcBase},
		{name: "service/Acme Corp", yaml: svcBase + "certified_by: Acme Corp\n"},
		// component — rejected
		{name: "component/IBM upper", yaml: compBase + "certified_by: IBM\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "'certified_by' must not be \"IBM\""},
		{name: "component/ibm lower", yaml: compBase + "certified_by: ibm\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "'certified_by' must not be \"IBM\""},
		{name: "component/IBM mixed", yaml: compBase + "certified_by: iBM\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "'certified_by' must not be \"IBM\""},
		{name: "component/zero-width space", yaml: compBase + "certified_by: \"IBM\\u200B\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "unsupported character"},
		{name: "component/padded IBM", yaml: compBase + "certified_by: \" IBM \"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "must not be \"IBM\""},
		{name: "component/full-width letters", yaml: compBase + "certified_by: \"Ａcme\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "compatibility characters"},
		{name: "component/too long", yaml: compBase + "certified_by: " + strings.Repeat("a", 65) + "\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "must not exceed 64 characters"},
		{name: "component/leading space", yaml: compBase + "certified_by: \" Acme Corp\"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "leading, trailing or repeated spaces"},
		{name: "component/trailing space", yaml: compBase + "certified_by: \"Acme Corp \"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "leading, trailing or repeated spaces"},
		{name: "component/repeated and trailing spaces", yaml: compBase + "certified_by: \"Acme  Corp \"\n", wantErrCode: http.StatusUnprocessableEntity, wantErrMsg: "leading, trailing or repeated spaces"},
		// component — allowed
		{name: "component/empty (absent)", yaml: compBase},
		{name: "component/Acme Corp", yaml: compBase + "certified_by: Acme Corp\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := bundlemetadata.ParseRootMetadata([]byte(tc.yaml))
			if tc.wantErrCode == 0 {
				require.NoError(t, err)
			} else {
				assertValidationError(t, err, tc.wantErrCode, tc.wantErrMsg)
			}
		})
	}
}
