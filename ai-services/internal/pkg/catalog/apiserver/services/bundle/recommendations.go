package bundle

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	bundlemetadata "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/bundle/validate/metadata"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/profiles"
	catalogtypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
)

// validateServiceModelRecommendations validates that any model recommendations declared in
// a service metadata.yaml match declared dependencies and valid catalog providers, models, and profiles.
func validateServiceModelRecommendations(catalog CatalogProvider, meta *bundlemetadata.ServiceMetadataYAML) error {
	if len(meta.Models) == 0 {
		return nil
	}

	depSet := make(map[string]bool, len(meta.Dependencies))
	for _, dep := range meta.Dependencies {
		depSet[dep.ID] = true
	}

	for _, contract := range meta.Models {
		if err := validateServiceModelContract(catalog, contract, depSet); err != nil {
			return err
		}
	}

	return nil
}

func validateServiceModelContract(catalog CatalogProvider, contract catalogtypes.ServiceModelContract, depSet map[string]bool) error {
	if strings.TrimSpace(contract.ComponentType) == "" {
		return validators.Unprocessable("metadata.yaml: models: 'componentType' is required")
	}

	if !depSet[contract.ComponentType] {
		return validators.Unprocessable("metadata.yaml: models: componentType %q is not declared in service dependencies", contract.ComponentType)
	}

	if catalog != nil && !catalog.IsModelComponentType(contract.ComponentType) {
		return validators.Unprocessable("metadata.yaml: models: componentType %q is not a model component type", contract.ComponentType)
	}

	for _, p := range contract.Providers {
		if err := validateContractProvider(catalog, contract.ComponentType, p); err != nil {
			return err
		}
	}

	return nil
}

func validateContractProvider(catalog CatalogProvider, compType string, p catalogtypes.ServiceProviderContract) error {
	if strings.TrimSpace(p.ProviderID) == "" {
		return validators.Unprocessable("metadata.yaml: models: provider 'id' is required for componentType %q", compType)
	}

	if catalog == nil {
		return nil
	}

	if !catalog.ComponentExists(compType, p.ProviderID) {
		return validators.Unprocessable("metadata.yaml: models: provider %q does not exist for component type %q", p.ProviderID, compType)
	}

	for _, rec := range p.Recommendations {
		if err := validateProviderRecommendation(catalog, compType, p.ProviderID, rec); err != nil {
			return err
		}
	}

	return nil
}

func validateProviderRecommendation(catalog CatalogProvider, compType, providerID string, rec catalogtypes.ModelRecommendation) error {
	if strings.TrimSpace(rec.Model) == "" {
		return validators.Unprocessable("metadata.yaml: models: recommendation 'model' is required for provider %q", providerID)
	}

	m, err := catalog.FindModel(compType, providerID, rec.Model)
	if err != nil {
		return fmt.Errorf("failed to check model %q for provider %q: %w", rec.Model, providerID, err)
	}
	if m == nil {
		return validators.Unprocessable("metadata.yaml: models: model %q is not supported by provider %q", rec.Model, providerID)
	}

	if rec.Profile != "" {
		if _, err := catalog.ResolveModelProfile(compType, providerID, rec.Model, rec.Profile); err != nil {
			// Only an unsupported profile is the uploader's mistake; anything else (e.g. an
			// unreadable profiles.yaml) is a server-side failure.
			if !errors.Is(err, profiles.ErrNotSupported) {
				return fmt.Errorf("failed to check profile %q for model %q under provider %q: %w", rec.Profile, rec.Model, providerID, err)
			}

			return validators.Unprocessable("metadata.yaml: models: profile %q is not valid for model %q under provider %q: %s", rec.Profile, rec.Model, providerID, err)
		}
	}

	return nil
}

// checkServiceRecommendationsAfterReplace returns a 409 ValidationError when replacing the model
// component identified by catalogID with newModels would leave a catalog service recommending a
// model or profile the new bundle no longer provides. newModels is nil when the new bundle is not
// a model bundle (e.g. it dropped category: models); it then provides no models, so any service
// recommending the provider is rejected. A provider no service recommends is never affected.
// It is a no-op when no catalog is available.
func (s *bundleService) checkServiceRecommendationsAfterReplace(catalogID string, newModels []catalogtypes.Model) error {
	if s.catalog == nil {
		return nil
	}

	compType, providerID, ok := splitCatalogID(catalogID)
	if !ok {
		return nil
	}

	profilesByModel := make(map[string][]string, len(newModels))
	for _, m := range newModels {
		profilesByModel[m.ID] = m.Profiles
	}

	return s.forEachServiceRecommendation(compType, providerID, func(svc catalogtypes.Service, rec catalogtypes.ModelRecommendation) error {
		modelProfiles, found := profilesByModel[rec.Model]
		if !found {
			return validators.Conflict("cannot replace bundle: service %q recommends model %q which the new bundle does not provide", svc.ID, rec.Model)
		}
		if rec.Profile != "" && !slices.Contains(modelProfiles, rec.Profile) {
			return validators.Conflict("cannot replace bundle: service %q recommends profile %q for model %q which the new bundle does not provide", svc.ID, rec.Profile, rec.Model)
		}

		return nil
	})
}

// checkNoServiceRecommendations returns a 409 ValidationError when a catalog service declares the
// provider identified by catalogID in its model recommendations, since deleting the bundle would
// leave that declaration pointing at a provider that no longer exists.
func (s *bundleService) checkNoServiceRecommendations(catalogType, catalogID string) error {
	if s.catalog == nil || catalogType != bundlemetadata.CatalogTypeComponent {
		return nil
	}

	compType, providerID, ok := splitCatalogID(catalogID)
	if !ok {
		return nil
	}

	services, err := s.catalog.ListServices()
	if err != nil {
		return fmt.Errorf("failed to check service model recommendations: %w", err)
	}

	for _, svc := range services {
		for _, contract := range svc.Models {
			if contract.ComponentType != compType {
				continue
			}
			for _, p := range contract.Providers {
				if p.ProviderID == providerID {
					return validators.Conflict("cannot delete bundle: service %q declares provider %q for component type %q in its model recommendations", svc.ID, providerID, compType)
				}
			}
		}
	}

	return nil
}

// forEachServiceRecommendation calls fn for every model recommendation that a catalog service
// declares for the given component type and provider, stopping at the first error.
func (s *bundleService) forEachServiceRecommendation(compType, providerID string, fn func(catalogtypes.Service, catalogtypes.ModelRecommendation) error) error {
	services, err := s.catalog.ListServices()
	if err != nil {
		return fmt.Errorf("failed to check service model recommendations: %w", err)
	}

	for _, svc := range services {
		for _, rec := range svc.ModelRecommendations(compType, providerID) {
			if err := fn(svc, rec); err != nil {
				return err
			}
		}
	}

	return nil
}
