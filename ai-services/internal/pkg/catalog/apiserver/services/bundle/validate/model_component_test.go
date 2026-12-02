package validate_test

import (
	"net/http"
	"testing"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate"
	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/stretchr/testify/require"
)

func validModelComponentMeta() *bundlemetadata.ComponentMetadataYAML {
	return &bundlemetadata.ComponentMetadataYAML{
		ID:          "vllm-custom",
		Type:        bundlemetadata.CatalogTypeComponent,
		Name:        "Custom vLLM",
		Description: "Custom provider",
		Version:     "1.0.0",
		ComponentType: types.ComponentType{
			ID: "llm",
		},
		Category: "models",
		LiteLLM: &types.LiteLLMConfig{
			Provider:    "hosted_vllm",
			ModelMode:   "chat",
			APIBasePath: "/v1",
		},
	}
}

const validModelsYAML = `
- id: ibm-granite/granite-4.1-8b-fp8
  name: Granite 4.1 8B FP8
  title: granite-4.1-8b-fp8
  description: Granite 4.1 model
  default_profile: standard
  profiles:
    - standard
    - compact-4k
`

const validProfilesYAML = `
- id: standard
  name: Standard
  description: 4 cards
  params:
    resources:
      memory: 214748364800
- id: compact-4k
  name: Compact
  description: 1 card
  params:
    resources:
      memory: 107374182400
`

func TestValidateModelComponent_NonModelSkipped(t *testing.T) {
	nonModelMeta := &bundlemetadata.ComponentMetadataYAML{
		ID:            "opensearch",
		Type:          bundlemetadata.CatalogTypeComponent,
		Name:          "OpenSearch",
		Description:   "Vector store",
		Version:       "1.0.0",
		ComponentType: types.ComponentType{ID: "vector_store"},
	}

	archive := buildArchive(t, map[string]string{
		"metadata.yaml": "dummy",
	})

	_, err := validate.ValidateModelComponent(archive, "bundle", nonModelMeta)
	require.NoError(t, err)
}

func TestValidateModelComponent_MissingLiteLLM(t *testing.T) {
	meta := validModelComponentMeta()
	meta.LiteLLM = nil

	archive := buildArchive(t, map[string]string{
		"models.yaml":   validModelsYAML,
		"profiles.yaml": validProfilesYAML,
	})

	_, err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'litellm' configuration is required")
}

func TestValidateModelComponent_InvalidLiteLLM(t *testing.T) {
	meta := validModelComponentMeta()
	meta.LiteLLM.APIBasePath = "v1" // missing leading slash

	archive := buildArchive(t, map[string]string{
		"models.yaml":   validModelsYAML,
		"profiles.yaml": validProfilesYAML,
	})

	_, err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "api_base_path' must start with '/'")
}

func TestValidateModelComponent_MissingModelsYAML(t *testing.T) {
	meta := validModelComponentMeta()

	archive := buildArchive(t, map[string]string{
		"profiles.yaml": validProfilesYAML,
	})

	_, err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "must contain 'models.yaml' at the root")
}

func TestValidateModelComponent_MissingProfilesYAML(t *testing.T) {
	meta := validModelComponentMeta()

	archive := buildArchive(t, map[string]string{
		"models.yaml": validModelsYAML,
	})

	_, err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "must contain 'profiles.yaml' at the root")
}

func TestValidateModelComponent_ProfileNotDefined(t *testing.T) {
	meta := validModelComponentMeta()

	invalidModels := `
- id: ibm-granite/granite-4.1-8b-fp8
  name: Granite 4.1 8B FP8
  title: granite-4.1-8b-fp8
  description: Granite 4.1 model
  default_profile: standard
  profiles:
    - standard
    - ghost-profile
`

	archive := buildArchive(t, map[string]string{
		"models.yaml":   invalidModels,
		"profiles.yaml": validProfilesYAML,
	})

	_, err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "references profile \"ghost-profile\" which is not defined in profiles.yaml")
}

func TestValidateModelComponent_DefaultProfileNotInProfilesList(t *testing.T) {
	meta := validModelComponentMeta()

	invalidModels := `
- id: ibm-granite/granite-4.1-8b-fp8
  name: Granite 4.1 8B FP8
  title: granite-4.1-8b-fp8
  description: Granite 4.1 model
  default_profile: standard
  profiles:
    - compact-4k
`

	archive := buildArchive(t, map[string]string{
		"models.yaml":   invalidModels,
		"profiles.yaml": validProfilesYAML,
	})

	_, err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "default_profile \"standard\" is not listed in its 'profiles'")
}

func TestValidateModelComponent_Valid(t *testing.T) {
	meta := validModelComponentMeta()

	archive := buildArchive(t, map[string]string{
		"models.yaml":   validModelsYAML,
		"profiles.yaml": validProfilesYAML,
	})

	_, err := validate.ValidateModelComponent(archive, "bundle", meta)
	require.NoError(t, err)
}

func TestValidateModelComponent_ValidReturnsModels(t *testing.T) {
	meta := validModelComponentMeta()

	archive := buildArchive(t, map[string]string{
		"models.yaml":   validModelsYAML,
		"profiles.yaml": validProfilesYAML,
	})

	got, err := validate.ValidateModelComponent(archive, "bundle", meta)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "ibm-granite/granite-4.1-8b-fp8", got[0].ID)
	require.Equal(t, []string{"standard", "compact-4k"}, got[0].Profiles)
}

func TestValidateModelComponent_NonModelReturnsNilModels(t *testing.T) {
	meta := &bundlemetadata.ComponentMetadataYAML{
		ID:            "opensearch",
		ComponentType: types.ComponentType{ID: "vector_store"},
	}

	got, err := validate.ValidateModelComponent(buildArchive(t, map[string]string{"metadata.yaml": "x"}), "bundle", meta)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestValidateModelComponent_InvalidContent(t *testing.T) {
	tests := []struct {
		name     string
		models   string
		profiles string
		wantMsg  string
	}{
		{
			name:     "non-integer memory",
			models:   validModelsYAML,
			profiles: "- id: standard\n  name: Standard\n  params:\n    resources:\n      memory: 200Gi\n- id: compact-4k\n  name: Compact\n  params:\n    resources:\n      memory: 1\n",
			wantMsg:  "invalid memory",
		},
		{
			name:     "accelerator count not int",
			models:   validModelsYAML,
			profiles: "- id: standard\n  name: Standard\n  params:\n    resources:\n      accelerators:\n        ibm.com/spyre_pf: many\n- id: compact-4k\n  name: Compact\n  params:\n    resources:\n      memory: 1\n",
			wantMsg:  "accelerator",
		},
		{
			name:     "duplicate profile id",
			models:   validModelsYAML,
			profiles: validProfilesYAML + "- id: standard\n  name: Again\n  params:\n    x: 1\n",
			wantMsg:  "duplicate profile id \"standard\"",
		},
		{
			name:     "duplicate model id",
			models:   validModelsYAML + validModelsYAML,
			profiles: validProfilesYAML,
			wantMsg:  "duplicate model id",
		},
		{
			name:     "missing default_profile",
			models:   "- id: m1\n  name: M1\n  profiles:\n    - standard\n",
			profiles: validProfilesYAML,
			wantMsg:  "'default_profile' is required",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			archive := buildArchive(t, map[string]string{
				"models.yaml":   tc.models,
				"profiles.yaml": tc.profiles,
			})
			_, err := validate.ValidateModelComponent(archive, "bundle", validModelComponentMeta())
			assertValidationError(t, err, http.StatusUnprocessableEntity, tc.wantMsg)
		})
	}
}

// Model validation (litellm, models.yaml, profiles.yaml) applies only to category: models.
// Components of any other category, or none, must not be affected by it, even when they
// ship unrelated or malformed files with those names.
func TestValidateModelComponent_OnlyAppliesToModelCategory(t *testing.T) {
	archive := buildArchive(t, map[string]string{
		"models.yaml":   "not: [valid",
		"profiles.yaml": "also: [broken",
	})

	for _, tc := range []struct {
		name     string
		category string
		litellm  *types.LiteLLMConfig
	}{
		{"no category", "", nil},
		{"custom category", "storage", nil},
		{"custom category with stray litellm", "custom", &types.LiteLLMConfig{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := &bundlemetadata.ComponentMetadataYAML{
				ID:            "my-store",
				Type:          bundlemetadata.CatalogTypeComponent,
				ComponentType: types.ComponentType{ID: "my_new_type"},
				Category:      tc.category,
				LiteLLM:       tc.litellm,
			}
			got, err := validate.ValidateModelComponent(archive, "bundle", meta)
			require.NoError(t, err)
			require.Nil(t, got)
		})
	}
}
