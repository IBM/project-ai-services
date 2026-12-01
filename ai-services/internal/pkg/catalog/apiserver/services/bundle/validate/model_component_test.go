package validate_test

import (
	"net/http"
	"testing"

	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate"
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

	err := validate.ValidateModelComponent(archive, "bundle", nonModelMeta)
	require.NoError(t, err)
}

func TestValidateModelComponent_MissingLiteLLM(t *testing.T) {
	meta := validModelComponentMeta()
	meta.LiteLLM = nil

	archive := buildArchive(t, map[string]string{
		"models.yaml":   validModelsYAML,
		"profiles.yaml": validProfilesYAML,
	})

	err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "'litellm' configuration is required")
}

func TestValidateModelComponent_InvalidLiteLLM(t *testing.T) {
	meta := validModelComponentMeta()
	meta.LiteLLM.APIBasePath = "v1" // missing leading slash

	archive := buildArchive(t, map[string]string{
		"models.yaml":   validModelsYAML,
		"profiles.yaml": validProfilesYAML,
	})

	err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "api_base_path' must start with '/'")
}

func TestValidateModelComponent_MissingModelsYAML(t *testing.T) {
	meta := validModelComponentMeta()

	archive := buildArchive(t, map[string]string{
		"profiles.yaml": validProfilesYAML,
	})

	err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "must contain 'models.yaml' at the root")
}

func TestValidateModelComponent_MissingProfilesYAML(t *testing.T) {
	meta := validModelComponentMeta()

	archive := buildArchive(t, map[string]string{
		"models.yaml": validModelsYAML,
	})

	err := validate.ValidateModelComponent(archive, "bundle", meta)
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

	err := validate.ValidateModelComponent(archive, "bundle", meta)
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

	err := validate.ValidateModelComponent(archive, "bundle", meta)
	assertValidationError(t, err, http.StatusUnprocessableEntity, "default_profile \"standard\" is not listed in its 'profiles'")
}

func TestValidateModelComponent_Valid(t *testing.T) {
	meta := validModelComponentMeta()

	archive := buildArchive(t, map[string]string{
		"models.yaml":   validModelsYAML,
		"profiles.yaml": validProfilesYAML,
	})

	err := validate.ValidateModelComponent(archive, "bundle", meta)
	require.NoError(t, err)
}
