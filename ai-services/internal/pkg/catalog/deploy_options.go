package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	dbmodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

// GetArchitectureDeployOptions returns deploy options for all services in an architecture.
// Global components are read from architecture metadata, service components from service metadata.
func (p *CatalogProvider) GetArchitectureDeployOptions(ctx context.Context, architectureID string) (*types.DeployOptionsArchitecture, error) {
	// Load architecture metadata
	arch, err := p.LoadArchitecture(architectureID)
	if err != nil {
		return nil, fmt.Errorf("architecture not found: %w", err)
	}

	// Build global components from architecture metadata
	globalComponents, err := p.buildGlobalComponents(ctx, arch.GlobalComponents)
	if err != nil {
		return nil, err
	}

	// Build services with their components from service metadata
	services, err := p.buildArchitectureServices(ctx, arch.Services)
	if err != nil {
		return nil, err
	}

	return &types.DeployOptionsArchitecture{
		ID:               arch.ID,
		Name:             arch.Name,
		Version:          arch.Version,
		GlobalComponents: globalComponents,
		Services:         services,
	}, nil
}

// buildGlobalComponents builds deploy options for global components.
func (p *CatalogProvider) buildGlobalComponents(ctx context.Context, compRefs []types.ComponentReference) ([]types.DeployOptionsComponent, error) {
	globalComponents := make([]types.DeployOptionsComponent, 0, len(compRefs))
	for _, compRef := range compRefs {
		component, err := p.buildDeployOptionsComponent(ctx, compRef.Type, false, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to build global component '%s': %w", compRef.Type, err)
		}
		globalComponents = append(globalComponents, *component)
	}

	return globalComponents, nil
}

// buildArchitectureServices builds deploy options for all services in an architecture.
func (p *CatalogProvider) buildArchitectureServices(ctx context.Context, svcRefs []types.ServiceReference) ([]types.DeployOptionsService, error) {
	services := make([]types.DeployOptionsService, 0, len(svcRefs))
	for _, svcRef := range svcRefs {
		deployOptionsService, err := p.buildSingleService(ctx, svcRef.ID)
		if err != nil {
			return nil, err
		}
		services = append(services, *deployOptionsService)
	}

	return services, nil
}

// buildSingleService builds deploy options for a single service.
func (p *CatalogProvider) buildSingleService(ctx context.Context, serviceID string) (*types.DeployOptionsService, error) {
	if _, err := p.resolveRuntimeType(""); err != nil {
		return nil, err
	}

	service, err := p.LoadService(serviceID)
	if err != nil {
		return nil, fmt.Errorf("failed to load service '%s': %w", serviceID, err)
	}

	// Load service runtime metadata to get version
	serviceVersion := p.getServiceVersion(service.ID)

	// Build all components for this service from its dependencies
	components, err := p.buildServiceComponents(ctx, service)
	if err != nil {
		return nil, err
	}

	// Load resources from runtime-specific metadata
	var resources *types.Resources
	runtimeMetadata, err := p.LoadServiceRuntimeMetadata(service.ID)
	if err == nil && runtimeMetadata.Resources != nil {
		// Convert RuntimeResources to types.Resources
		resources = &types.Resources{
			CPU:          runtimeMetadata.Resources.CPU,
			Memory:       runtimeMetadata.Resources.Memory,
			Storage:      runtimeMetadata.Resources.Storage,
			Accelerators: runtimeMetadata.Resources.Accelerators,
		}
	}

	deployOptionsService := &types.DeployOptionsService{
		ID:         service.ID,
		Name:       service.Name,
		Version:    serviceVersion,
		Components: components,
		Resources:  resources,
		// Derive accepts_datasource and copy datasource config from catalog YAML so the UI knows whether to
		// render a connector picker for this service and which providers are supported.
		AcceptsDatasource: service.Datasource != nil,
		Datasource:        service.Datasource.ResolveDefaults(),
	}

	// Only add schema if the service has non-empty schema properties
	p.addServiceSchemaIfPresent(ctx, deployOptionsService, service.ID)

	return deployOptionsService, nil
}

// buildServiceComponents builds deploy options components for a service's dependencies.
func (p *CatalogProvider) buildServiceComponents(ctx context.Context, service *types.Service) ([]types.DeployOptionsComponent, error) {
	components := make([]types.DeployOptionsComponent, 0, len(service.Dependencies))
	for _, dep := range service.Dependencies {
		component, err := p.buildDeployOptionsComponent(ctx, dep.ID, true, service)
		if err != nil {
			return nil, fmt.Errorf("failed to build component '%s' for service '%s': %w", dep.ID, service.ID, err)
		}
		components = append(components, *component)
	}

	return components, nil
}

// getServiceVersion retrieves the version for a service, returning empty string if not found.
func (p *CatalogProvider) getServiceVersion(serviceID string) string {
	if _, err := p.resolveRuntimeType(""); err != nil {
		return ""
	}

	if runtimeMetadata, err := p.LoadServiceRuntimeMetadata(serviceID); err == nil {
		return runtimeMetadata.Version
	}

	return ""
}

// addServiceSchemaIfPresent adds schema URL to service if it has non-empty properties.
// The URL includes ?runtime= so the UI fetches the correct runtime-specific schema.
func (p *CatalogProvider) addServiceSchemaIfPresent(ctx context.Context, deployOptionsService *types.DeployOptionsService, serviceID string) {
	runtimeType, err := p.resolveRuntimeType("")
	if err != nil {
		return
	}

	scopedProvider, err := p.WithRuntime(runtimeType)
	if err != nil {
		return
	}
	if schema, err := scopedProvider.GetServiceParams(ctx, serviceID); err == nil && hasNonEmptyProperties(schema) {
		deployOptionsService.Schema = fmt.Sprintf("/api/v1/services/%s/params?runtime=%s", serviceID, runtimeType)
	}
}

// GetServiceDeployOptions returns deploy options for a specific service.
func (p *CatalogProvider) GetServiceDeployOptions(ctx context.Context, serviceID string) (*types.DeployOptionsService, error) {
	resolvedRuntimeType, err := p.resolveRuntimeType("")
	if err != nil {
		return nil, err
	}

	// Load service metadata
	service, err := p.LoadService(serviceID)
	if err != nil {
		return nil, fmt.Errorf("service not found: %w", err)
	}

	// Load service runtime metadata to get version
	serviceVersion := ""
	if runtimeMetadata, err := p.LoadServiceRuntimeMetadata(service.ID); err == nil {
		serviceVersion = runtimeMetadata.Version
	}

	// Build components list
	components := make([]types.DeployOptionsComponent, 0, len(service.Dependencies))
	for _, dep := range service.Dependencies {
		component, err := p.buildDeployOptionsComponent(ctx, dep.ID, true, service)
		if err != nil {
			logger.ErrorfCtx(ctx, "failed to build component '%s': %v", dep.ID, err)

			continue
		}
		components = append(components, *component)
	}

	// Load resources from runtime-specific metadata
	var resources *types.Resources
	runtimeMetadata, err := p.LoadServiceRuntimeMetadata(service.ID)
	if err == nil && runtimeMetadata.Resources != nil {
		// Convert RuntimeResources to types.Resources
		resources = &types.Resources{
			CPU:          runtimeMetadata.Resources.CPU,
			Memory:       runtimeMetadata.Resources.Memory,
			Storage:      runtimeMetadata.Resources.Storage,
			Accelerators: runtimeMetadata.Resources.Accelerators,
		}
	}

	deployOptions := &types.DeployOptionsService{
		ID:                service.ID,
		Name:              service.Name,
		Version:           serviceVersion,
		Components:        components,
		Resources:         resources,
		AcceptsDatasource: service.Datasource != nil,
		Datasource:        service.Datasource.ResolveDefaults(),
	}

	// Only add schema if the service has non-empty schema properties.
	// Include ?runtime= so the UI fetches the correct runtime-specific schema.
	if schema, err := p.GetServiceParams(ctx, serviceID); err == nil && hasNonEmptyProperties(schema) {
		deployOptions.Schema = fmt.Sprintf("/api/v1/services/%s/params?runtime=%s", serviceID, resolvedRuntimeType)
	}

	return deployOptions, nil
}

// buildDeployOptionsComponent builds a DeployOptionsComponent for a given component type.
// includeResources controls whether to include resource information in providers.
// service is the service the component belongs to, or nil for a global component; it supplies the
// model recommendations of model providers.
func (p *CatalogProvider) buildDeployOptionsComponent(ctx context.Context, componentType string, includeResources bool, service *types.Service) (*types.DeployOptionsComponent, error) {
	// List all components of this type
	allComponents, err := p.ListComponents()
	if err != nil {
		return nil, fmt.Errorf("failed to list components: %w", err)
	}

	// Filter components by type and build providers
	providers := make([]types.DeployOptionsProvider, 0, len(allComponents))
	var componentName, category string

	for _, comp := range allComponents {
		if comp.ComponentType.ID != componentType {
			continue
		}

		// Get component name from first matching component
		if componentName == "" && comp.ComponentType.Name != "" {
			componentName = comp.ComponentType.Name
		}

		// Get the category from the first matching component that declares one
		if category == "" {
			category = comp.Category
		}

		// Build provider with version, resources and schema
		provider := p.buildProvider(ctx, comp, componentType, includeResources)
		if comp.Category == constants.ComponentCategoryModels {
			applyModelOptions(&provider, comp.ComponentType, service)
		}
		providers = append(providers, provider)
	}

	// Return error if no providers found for this component type
	if len(providers) == 0 {
		return nil, fmt.Errorf("no providers found for component type '%s'", componentType)
	}

	return &types.DeployOptionsComponent{
		Type:      componentType,
		Name:      componentName,
		Category:  category,
		Providers: providers,
	}, nil
}

// applyModelOptions adds the model selector links of a local model provider. Instances lists the
// Running and connected models; the UI appends the provider_id and model of its selection.
// Recommendations are the service's own, and only set when it declares some.
func applyModelOptions(provider *types.DeployOptionsProvider, componentType types.ComponentType, service *types.Service) {
	provider.Models = &types.DeployOptionsLink{
		Name: componentType.Name,
		URL:  fmt.Sprintf(constants.CatalogModelsURLFormat, constants.DeploymentTypeLocal, componentType.ID),
	}
	provider.Instances = &types.DeployOptionsLink{
		Name: "Instances",
		URL:  fmt.Sprintf(constants.ModelInstancesURLFormat, dbmodels.ComponentStatusRunning, dbmodels.ConnectorStatusConnected),
	}

	if service != nil {
		provider.Recommendations = service.ModelRecommendations(componentType.ID, provider.ID)
	}
}

// buildProvider builds a DeployOptionsProvider from a component, including version, resources and schema if applicable.
func (p *CatalogProvider) buildProvider(ctx context.Context, comp types.Component, componentType string, includeResources bool) types.DeployOptionsProvider {
	runtimeType, err := p.resolveRuntimeType("")
	if err != nil {
		return types.DeployOptionsProvider{
			ID:          comp.ID,
			Name:        comp.Name,
			Description: comp.Description,
			Default:     comp.Default,
		}
	}

	// Load component runtime metadata
	providerVersion := ""
	var resources *types.Resources

	if runtimeMetadata, err := p.LoadComponentRuntimeMetadata(componentType, comp.ID); err == nil {
		providerVersion = runtimeMetadata.Version

		// Only include resources if requested and available
		if includeResources && runtimeMetadata.Resources != nil {
			resources = &types.Resources{
				CPU:          runtimeMetadata.Resources.CPU,
				Memory:       runtimeMetadata.Resources.Memory,
				Storage:      runtimeMetadata.Resources.Storage,
				Accelerators: runtimeMetadata.Resources.Accelerators,
			}
		}
	}

	provider := types.DeployOptionsProvider{
		ID:          comp.ID,
		Name:        comp.Name,
		Description: comp.Description,
		Version:     providerVersion,
		Default:     comp.Default,
		Resources:   resources,
	}

	// Only add schema if the schema file has non-empty properties.
	// Include ?runtime= so the UI fetches the correct runtime-specific schema.
	if schema, err := p.GetComponentProviderParams(ctx, componentType, comp.ID); err == nil && hasNonEmptyProperties(schema) {
		provider.Schema = fmt.Sprintf("/api/v1/components/%s/providers/%s/params?runtime=%s", componentType, comp.ID, runtimeType)
	}

	return provider
}

// hasNonEmptyProperties checks if a schema has non-empty properties.
func hasNonEmptyProperties(schema map[string]any) bool {
	if properties, ok := schema["properties"].(map[string]any); ok {
		return len(properties) > 0
	}

	return false
}

// GetComponentProviderParams returns the JSON schema for a specific provider's configuration.
// If the schema file is not present, returns an empty schema instead of failing.
func (p *CatalogProvider) GetComponentProviderParams(ctx context.Context, componentType, providerID string) (map[string]any, error) {
	runtimePath, err := p.resolveRuntimeType("")
	if err != nil {
		return nil, err
	}

	// Verify component exists and get its path
	_, err = p.LoadComponent(componentType, providerID)
	if err != nil {
		return nil, fmt.Errorf("component provider not found: %w", err)
	}

	componentKey := fmt.Sprintf("%s/%s", componentType, providerID)
	componentPath, err := p.GetCatalogItemPath(componentKey)
	if err != nil {
		return nil, fmt.Errorf("failed to get component path: %w", err)
	}

	itemFS, err := p.GetItemFS(componentKey)
	if err != nil {
		return nil, fmt.Errorf("failed to get component filesystem: %w", err)
	}

	schemaPath := filepath.Join(componentPath, runtimePath, "values.schema.json")
	schemaData, err := itemFS.Open(schemaPath)
	if err != nil {
		// Schema file is optional — return an empty schema rather than failing.
		logger.WarningfCtx(ctx, "schema file not found at '%s': %v", schemaPath, err)

		return map[string]any{}, nil
	}
	defer func() {
		if closeErr := schemaData.Close(); closeErr != nil {
			logger.WarningfCtx(ctx, "failed to close schema file: %v", closeErr)
		}
	}()

	var schema map[string]any
	if err := json.NewDecoder(schemaData).Decode(&schema); err != nil {
		return nil, fmt.Errorf("failed to parse schema: %w", err)
	}

	return schema, nil
}

// GetConnectorProviderParams returns the raw JSON schema bytes for a specific connector
// provider's configuration, preserving the property order defined in schema.json.
// If the schema file is not present, returns an empty JSON object instead of failing.
func (p *CatalogProvider) GetConnectorProviderParams(ctx context.Context, connectorType, providerID string) (json.RawMessage, error) {
	_, err := p.LoadConnector(connectorType, providerID)
	if err != nil {
		return nil, fmt.Errorf("connector provider not found: %w", err)
	}

	connectorKey := fmt.Sprintf("%s/%s", connectorType, providerID)
	connectorPath, err := p.GetCatalogItemPath(connectorKey)
	if err != nil {
		return nil, fmt.Errorf("failed to get connector path: %w", err)
	}

	itemFS, err := p.GetItemFS(connectorKey)
	if err != nil {
		return nil, fmt.Errorf("failed to get connector filesystem: %w", err)
	}

	schemaPath := filepath.Join(connectorPath, "schema.json")
	schemaFile, err := itemFS.Open(schemaPath)
	if err != nil {
		// Schema file is optional — return an empty JSON object rather than failing.
		logger.WarningfCtx(ctx, "schema file not found at '%s': %v", schemaPath, err)

		return json.RawMessage("{}"), nil
	}
	defer func() {
		if closeErr := schemaFile.Close(); closeErr != nil {
			logger.WarningfCtx(ctx, "failed to close schema file: %v", closeErr)
		}
	}()

	var raw json.RawMessage
	if err := json.NewDecoder(schemaFile).Decode(&raw); err != nil {
		return nil, fmt.Errorf("failed to parse schema: %w", err)
	}

	return raw, nil
}

// GetServiceParams returns the JSON schema for a specific service's configuration.
// If the schema file is not present, returns an empty schema instead of failing.
func (p *CatalogProvider) GetServiceParams(ctx context.Context, serviceID string) (map[string]any, error) {
	raw, err := p.GetServiceParamsRaw(ctx, serviceID)
	if err != nil {
		return nil, err
	}

	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fmt.Errorf("failed to parse schema: %w", err)
	}

	return schema, nil
}

// GetServiceParamsRaw returns the raw JSON schema bytes for a specific service's configuration,
// preserving the property order defined in values.schema.json (a decoded map loses it).
// If the schema file is not present, returns an empty JSON object instead of failing.
func (p *CatalogProvider) GetServiceParamsRaw(ctx context.Context, serviceID string) (json.RawMessage, error) {
	runtimePath, err := p.resolveRuntimeType("")
	if err != nil {
		return nil, err
	}

	// Verify service exists and get its path
	_, err = p.LoadService(serviceID)
	if err != nil {
		return nil, fmt.Errorf("service not found: %w", err)
	}

	servicePath, err := p.GetCatalogItemPath(serviceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get service path: %w", err)
	}

	itemFS, err := p.GetItemFS(serviceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get service filesystem: %w", err)
	}

	schemaPath := filepath.Join(servicePath, runtimePath, "values.schema.json")
	schemaFile, err := itemFS.Open(schemaPath)
	if err != nil {
		// Schema file is optional — return an empty schema rather than failing.
		logger.WarningfCtx(ctx, "schema file not found at '%s': %v", schemaPath, err)

		return json.RawMessage("{}"), nil
	}
	defer func() {
		if closeErr := schemaFile.Close(); closeErr != nil {
			logger.WarningfCtx(ctx, "failed to close schema file: %v", closeErr)
		}
	}()

	var raw json.RawMessage
	if err := json.NewDecoder(schemaFile).Decode(&raw); err != nil {
		return nil, fmt.Errorf("failed to parse schema: %w", err)
	}

	return raw, nil
}

// Made with Bob
