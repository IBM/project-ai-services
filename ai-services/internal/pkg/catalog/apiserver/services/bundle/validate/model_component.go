package validate

import (
	"archive/tar"
	"slices"
	"strings"

	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/profiles"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
)

// bundleProviderID stands in for the provider id when a bundle's profiles are resolved before
// the bundle is installed; it only appears in error messages.
const bundleProviderID = "bundle"

// ValidateModelComponent validates the model-specific files (models.yaml, profiles.yaml)
// and metadata (litellm configuration) when a component bundle declares category: models.
// It dynamically enforces model and hardware profile contracts without hardcoding component types.
//
// It returns the models the bundle declares, or nil when the bundle is not a model component.
func ValidateModelComponent(archiveBytes []byte, topDir string, meta *bundlemetadata.ComponentMetadataYAML) ([]types.Model, error) {
	if meta == nil || meta.Category != constants.ComponentCategoryModels {
		return nil, nil
	}

	if err := validateLiteLLMConfig(meta.LiteLLM); err != nil {
		return nil, err
	}

	modelsBytes, profilesBytes, err := readModelFiles(archiveBytes, topDir)
	if err != nil {
		return nil, err
	}

	modelsList, err := validateModelsYAML(modelsBytes)
	if err != nil {
		return nil, err
	}

	profilesList, err := validateProfilesYAML(profilesBytes)
	if err != nil {
		return nil, err
	}

	if err := crossValidateModelsAndProfiles(modelsList, profilesList); err != nil {
		return nil, err
	}

	return modelsList, nil
}

// readModelFiles returns the content of models.yaml and profiles.yaml at the bundle root.
// Only those two files are buffered; every other file of the archive is skipped unread.
func readModelFiles(archiveBytes []byte, topDir string) (modelsBytes, profilesBytes []byte, err error) {
	wantContent := func(name string) bool {
		rel := stripTopDir(name, topDir)

		return rel == constants.ModelsFileName || rel == profiles.FileName
	}

	err = scanEntriesWithContent(archiveBytes, wantContent, func(name string, _ *tar.Header, content []byte) (bool, error) {
		switch stripTopDir(name, topDir) {
		case constants.ModelsFileName:
			modelsBytes = content
		case profiles.FileName:
			profilesBytes = content
		}

		return false, nil
	})

	return modelsBytes, profilesBytes, err
}

func validateLiteLLMConfig(cfg *types.LiteLLMConfig) error {
	if cfg == nil {
		return validators.Unprocessable("metadata.yaml: 'litellm' configuration is required for category: models")
	}

	if strings.TrimSpace(cfg.Provider) == "" {
		return validators.Unprocessable("metadata.yaml: litellm: 'provider' is required")
	}

	if strings.TrimSpace(cfg.ModelMode) == "" {
		return validators.Unprocessable("metadata.yaml: litellm: 'model_mode' is required")
	}

	if strings.TrimSpace(cfg.APIBasePath) == "" {
		return validators.Unprocessable("metadata.yaml: litellm: 'api_base_path' is required")
	}

	if !strings.HasPrefix(cfg.APIBasePath, "/") {
		return validators.Unprocessable("metadata.yaml: litellm: 'api_base_path' must start with '/'")
	}

	return nil
}

func validateModelsYAML(data []byte) ([]types.Model, error) {
	if len(data) == 0 {
		return nil, validators.Unprocessable("model component bundle must contain '%s' at the root", constants.ModelsFileName)
	}

	list, err := models.Parse(data)
	if err != nil {
		return nil, validators.Unprocessable("%s", err)
	}

	if len(list) == 0 {
		return nil, validators.Unprocessable("%s must contain at least one model", constants.ModelsFileName)
	}

	seen := make(map[string]struct{}, len(list))
	for _, m := range list {
		if err := validateModelEntry(m); err != nil {
			return nil, err
		}
		if _, dup := seen[m.ID]; dup {
			return nil, validators.Unprocessable("%s: duplicate model id %q", constants.ModelsFileName, m.ID)
		}
		seen[m.ID] = struct{}{}
	}

	return list, nil
}

func validateModelEntry(m types.Model) error {
	if strings.TrimSpace(m.ID) == "" {
		return validators.Unprocessable("%s: model 'id' is required", constants.ModelsFileName)
	}
	if strings.TrimSpace(m.Name) == "" {
		return validators.Unprocessable("%s: model %q: 'name' is required", constants.ModelsFileName, m.ID)
	}
	if len(m.Profiles) == 0 {
		return validators.Unprocessable("%s: model %q must specify at least one profile in 'profiles'", constants.ModelsFileName, m.ID)
	}
	if strings.TrimSpace(m.DefaultProfile) == "" {
		return validators.Unprocessable("%s: model %q: 'default_profile' is required", constants.ModelsFileName, m.ID)
	}

	return nil
}

func validateProfilesYAML(data []byte) ([]profiles.Profile, error) {
	if len(data) == 0 {
		return nil, validators.Unprocessable("model component bundle must contain '%s' at the root", profiles.FileName)
	}

	list, err := profiles.Parse(data)
	if err != nil {
		return nil, validators.Unprocessable("%s", err)
	}

	if len(list) == 0 {
		return nil, validators.Unprocessable("%s must contain at least one profile", profiles.FileName)
	}

	seen := make(map[string]struct{}, len(list))
	for _, pr := range list {
		if err := validateProfileEntry(pr); err != nil {
			return nil, err
		}
		if _, dup := seen[pr.ID]; dup {
			return nil, validators.Unprocessable("%s: duplicate profile id %q", profiles.FileName, pr.ID)
		}
		seen[pr.ID] = struct{}{}
	}

	return list, nil
}

func validateProfileEntry(pr profiles.Profile) error {
	if strings.TrimSpace(pr.ID) == "" {
		return validators.Unprocessable("%s: profile 'id' is required", profiles.FileName)
	}
	if strings.TrimSpace(pr.Name) == "" {
		return validators.Unprocessable("%s: profile %q: 'name' is required", profiles.FileName, pr.ID)
	}
	if pr.Params == nil {
		return validators.Unprocessable("%s: profile %q: 'params' is required", profiles.FileName, pr.ID)
	}

	return nil
}

func crossValidateModelsAndProfiles(modelsList []types.Model, profilesList []profiles.Profile) error {
	profilesMap := profiles.ByID(profilesList)

	for i := range modelsList {
		m := &modelsList[i]

		if !slices.Contains(m.Profiles, m.DefaultProfile) {
			return validators.Unprocessable("%s: model %q default_profile %q is not listed in its 'profiles'", constants.ModelsFileName, m.ID, m.DefaultProfile)
		}

		// Build the deploy profiles exactly as the catalog does at runtime. This rejects a model
		// that lists an undefined profile, and a malformed resources section (e.g. non-integer
		// memory), at upload time instead of breaking the model's deploy options later.
		if _, err := models.BuildDeployProfiles(m, profilesMap, bundleProviderID, types.Resources{}); err != nil {
			return validators.Unprocessable("%s: %s", profiles.FileName, err)
		}
	}

	return nil
}
