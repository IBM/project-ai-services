package validate

import (
	"archive/tar"
	"fmt"
	"net/http"
	"slices"
	"strings"

	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/profiles"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"go.yaml.in/yaml/v3"
)

// ValidateModelComponent validates the model-specific files (models.yaml, profiles.yaml)
// and metadata (litellm configuration) when a component bundle declares category: models.
// It dynamically enforces model and hardware profile contracts without hardcoding component types.
func ValidateModelComponent(archiveBytes []byte, topDir string, meta *bundlemetadata.ComponentMetadataYAML) error {
	if meta == nil || meta.Category != constants.ComponentCategoryModels {
		return nil
	}

	if err := validateLiteLLMConfig(meta.LiteLLM); err != nil {
		return err
	}

	var modelsBytes, profilesBytes []byte
	err := scanEntriesWithContent(archiveBytes, func(name string, hdr *tar.Header, content []byte) (bool, error) {
		rel := stripTopDir(name, topDir)
		switch rel {
		case constants.ModelsFileName:
			modelsBytes = content
		case profiles.FileName:
			profilesBytes = content
		}

		return false, nil
	})
	if err != nil {
		return err
	}

	modelsList, err := validateModelsYAML(modelsBytes)
	if err != nil {
		return err
	}

	profilesMap, err := validateProfilesYAML(profilesBytes)
	if err != nil {
		return err
	}

	return crossValidateModelsAndProfiles(modelsList, profilesMap)
}

func validateLiteLLMConfig(cfg *types.LiteLLMConfig) error {
	if cfg == nil {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "metadata.yaml: 'litellm' configuration is required for category: models",
		}
	}

	if strings.TrimSpace(cfg.Provider) == "" {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "metadata.yaml: litellm: 'provider' is required",
		}
	}

	if strings.TrimSpace(cfg.ModelMode) == "" {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "metadata.yaml: litellm: 'model_mode' is required",
		}
	}

	if strings.TrimSpace(cfg.APIBasePath) == "" {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "metadata.yaml: litellm: 'api_base_path' is required",
		}
	}

	if !strings.HasPrefix(cfg.APIBasePath, "/") {
		return &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "metadata.yaml: litellm: 'api_base_path' must start with '/'",
		}
	}

	return nil
}

func validateModelsYAML(data []byte) ([]types.Model, error) {
	if len(data) == 0 {
		return nil, &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("model component bundle must contain '%s' at the root", constants.ModelsFileName),
		}
	}

	var list []types.Model
	if err := yaml.Unmarshal(data, &list); err != nil {
		return nil, &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("failed to parse %s: %s", constants.ModelsFileName, err),
		}
	}

	if len(list) == 0 {
		return nil, &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("%s must contain at least one model", constants.ModelsFileName),
		}
	}

	for _, m := range list {
		if strings.TrimSpace(m.ID) == "" {
			return nil, &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("%s: model 'id' is required", constants.ModelsFileName),
			}
		}
		if strings.TrimSpace(m.Name) == "" {
			return nil, &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("%s: model %q: 'name' is required", constants.ModelsFileName, m.ID),
			}
		}
		if len(m.Profiles) == 0 {
			return nil, &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("%s: model %q must specify at least one profile in 'profiles'", constants.ModelsFileName, m.ID),
			}
		}
		if strings.TrimSpace(m.DefaultProfile) == "" {
			return nil, &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("%s: model %q: 'default_profile' is required", constants.ModelsFileName, m.ID),
			}
		}
	}

	return list, nil
}

func validateProfilesYAML(data []byte) (map[string]profiles.Profile, error) {
	if len(data) == 0 {
		return nil, &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("model component bundle must contain '%s' at the root", profiles.FileName),
		}
	}

	var list []profiles.Profile
	if err := yaml.Unmarshal(data, &list); err != nil {
		return nil, &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("failed to parse %s: %s", profiles.FileName, err),
		}
	}

	if len(list) == 0 {
		return nil, &validators.ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("%s must contain at least one profile", profiles.FileName),
		}
	}

	res := make(map[string]profiles.Profile, len(list))
	for _, pr := range list {
		if strings.TrimSpace(pr.ID) == "" {
			return nil, &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("%s: profile 'id' is required", profiles.FileName),
			}
		}
		if strings.TrimSpace(pr.Name) == "" {
			return nil, &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("%s: profile %q: 'name' is required", profiles.FileName, pr.ID),
			}
		}
		if pr.Params == nil {
			return nil, &validators.ValidationError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("%s: profile %q: 'params' is required", profiles.FileName, pr.ID),
			}
		}
		res[pr.ID] = pr
	}

	return res, nil
}

func crossValidateModelsAndProfiles(modelsList []types.Model, profilesMap map[string]profiles.Profile) error {
	for _, m := range modelsList {
		if _, ok := profilesMap[m.DefaultProfile]; !ok {
			return &validators.ValidationError{
				Code: http.StatusUnprocessableEntity,
				Message: fmt.Sprintf(
					"%s: model %q default_profile %q is not defined in %s",
					constants.ModelsFileName, m.ID, m.DefaultProfile, profiles.FileName,
				),
			}
		}

		if !slices.Contains(m.Profiles, m.DefaultProfile) {
			return &validators.ValidationError{
				Code: http.StatusUnprocessableEntity,
				Message: fmt.Sprintf(
					"%s: model %q default_profile %q is not listed in its 'profiles'",
					constants.ModelsFileName, m.ID, m.DefaultProfile,
				),
			}
		}

		for _, profID := range m.Profiles {
			if _, ok := profilesMap[profID]; !ok {
				return &validators.ValidationError{
					Code: http.StatusUnprocessableEntity,
					Message: fmt.Sprintf(
						"%s: model %q references profile %q which is not defined in %s",
						constants.ModelsFileName, m.ID, profID, profiles.FileName,
					),
				}
			}
		}
	}

	return nil
}
