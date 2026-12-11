package applicationservice

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	apimodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deletion"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment"
	modelhelpers "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/models/helpers"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/worker"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	catalogmodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

// DatasourceConnector is the minimal interface used by ApplicationServiceBase for
// post-deploy connector attachment. It exposes only ConnectDatasourcesToApplication,
// which is the single method called after a successful deployment. This narrow interface
// breaks the import cycle between the application_service and repository packages.
type DatasourceConnector interface {
	ConnectDatasourcesToApplication(ctx context.Context, applicationID uuid.UUID, userID string, datasourceIDs []uuid.UUID, policy types.ConnectPolicy, serviceParams apimodels.ServiceParams) (*apimodels.ConnectDatasourcesResponse, error)
}

// ValidationError represents a validation error with HTTP status code.
type ValidationError = validators.ValidationError

// ListApplicationsRequest contains parameters for listing applications.
type ListApplicationsRequest struct {
	Page           int
	PageSize       int
	DeploymentType string
	CatalogID      string
	Search         string // Optional: case-insensitive substring search on the application name
	CreatedBy      string // Optional: filter by created_by (owner)
}

// DeleteApplicationResponse is the response body for a delete application request.
type DeleteApplicationResponse struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// ValidatePaginationParams validates and returns pagination parameters with defaults.
func ValidatePaginationParams(page, pageSize int) (int, int, error) {
	// Apply defaults
	if page == 0 {
		page = constants.MinPage
	}
	if pageSize == 0 {
		pageSize = constants.DefaultPageSize
	}

	// Validate page
	if page < constants.MinPage {
		return 0, 0, fmt.Errorf("invalid page parameter: must be a positive integer")
	}

	// Validate page_size
	if pageSize < constants.MinPage || pageSize > constants.MaxPageSize {
		return 0, 0, fmt.Errorf("invalid page_size parameter: must be between 1 and %d", constants.MaxPageSize)
	}

	return page, pageSize, nil
}

// ApplicationServiceBase holds the fields and methods that are identical across all
// runtime implementations. The Podman and OpenShift concrete service types embed this
// struct and inherit these methods without any changes.
type ApplicationServiceBase struct {
	AppRepo               dbrepo.ApplicationRepository
	ServiceRepo           dbrepo.ServiceRepository
	ComponentRepo         dbrepo.ComponentRepository
	ConnectorRepo         dbrepo.ConnectorRepository
	ServiceDependencyRepo dbrepo.ServiceDependencyRepository
	Provider              *catalog.CatalogProvider
	DeploymentPlanner     *deployment.DeploymentPlanner
	DeploymentExecutor    *deployment.DeploymentExecutor
	DeletionExecutor      *deletion.DeletionExecutor
	Validator             *validators.ApplicationValidator

	// DeploymentRegistry tracks in-flight deployments so they can be cancelled
	// by a concurrent delete request. Nil means no cancellation (e.g. OpenShift stub).
	DeploymentRegistry *DeploymentRegistry

	// DatasourceService is optional. When set, connector refs supplied in the create
	// request are propagated to eligible Digitize services after the application reaches
	// Running status. When nil, connector attachment is skipped (e.g. test environments
	// where no datasource service is configured).
	DatasourceService DatasourceConnector

	// Workers resolves the worker an application deploys to and the runtime used to reach it.
	Workers worker.Resolver

	// Models records the model components of an application, which the model service owns.
	Models deployment.ModelManager
}

// createRuntime returns the runtime.Runtime appropriate for app.
// Every application has a WorkerID (NOT NULL column, migration 20260801000003). It
// resolves the worker name and builds a RemoteRuntime over the gRPC CommandStream —
// this covers both the "Local" worker and actual remote workers.
func (s *ApplicationServiceBase) createRuntime(ctx context.Context, app *models.Application) (runtime.Runtime, error) {
	if app.WorkerID == nil {
		return nil, fmt.Errorf("application %s has no worker_id: every application must be deployed through a worker", app.ID)
	}

	workerName, _, err := s.Workers.Info(ctx, *app.WorkerID)
	if err != nil {
		return nil, err
	}

	if workerName == "" {
		return nil, fmt.Errorf("worker %s for application %s is not registered", app.WorkerID, app.ID)
	}

	return s.Workers.NewRuntime(ctx, workerName, catalogutils.AppNamespace(app.ID))
}

// buildWorkerInfo resolves the worker name and runtime type for the given worker UUID.
// It also finds workers that are no longer connected.
func (s *ApplicationServiceBase) buildWorkerInfo(ctx context.Context, workerID uuid.UUID) (*types.ApplicationWorker, error) {
	name, rtStr, err := s.Workers.Info(ctx, workerID)
	if err != nil {
		return nil, err
	}

	return &types.ApplicationWorker{
		ID:          workerID.String(),
		Name:        name,
		RuntimeType: rtStr,
	}, nil
}

// buildApplication creates an Application from a models.Application.
func (s *ApplicationServiceBase) buildApplication(ctx context.Context, app models.Application) (types.Application, error) {
	// Get type (display name) from catalog metadata
	typeName, err := s.getApplicationType(app.CatalogID, app.DeploymentType)
	if err != nil {
		return types.Application{}, fmt.Errorf("failed to get application type for catalog_id '%s': %w", app.CatalogID, err)
	}

	appData := types.Application{
		ID:             app.ID.String(),
		Name:           app.Name,
		CatalogID:      app.CatalogID,
		DeploymentType: string(app.DeploymentType),
		Type:           typeName,
		Status:         string(app.Status),
		Message:        app.Message,
		Version:        app.Version,
		CreatedAt:      app.CreatedAt.Format(constants.RFC3339WithTimezone),
		UpdatedAt:      app.UpdatedAt.Format(constants.RFC3339WithTimezone),
	}

	if app.WorkerID == nil {
		return types.Application{}, fmt.Errorf("application %s has no worker_id", app.ID)
	}

	worker, err := s.buildWorkerInfo(ctx, *app.WorkerID)
	if err != nil {
		return types.Application{}, fmt.Errorf("failed to resolve worker for application %s: %w", app.ID, err)
	}

	appData.Worker = worker

	// Add services array only for architectures (not for individual services)
	if app.DeploymentType == models.DeploymentTypeArchitectures && len(app.Services) > 0 {
		appData.Services = s.buildServiceStatuses(app.Services)
	}

	return appData, nil
}

// buildServiceStatuses creates ApplicationService array from models.Service slice.
func (s *ApplicationServiceBase) buildServiceStatuses(services []models.Service) []types.ApplicationService {
	statuses := make([]types.ApplicationService, 0, len(services))

	for _, svc := range services {
		// Get service display name from catalog metadata
		serviceDisplayName := svc.CatalogID // Default to catalog_id
		if service, err := s.Provider.LoadService(svc.CatalogID); err == nil && service.Name != "" {
			serviceDisplayName = service.Name
		}

		statuses = append(statuses, types.ApplicationService{
			ID:      svc.ID.String(),
			Type:    serviceDisplayName,
			Status:  string(svc.Status),
			Message: svc.Message,
		})
	}

	return statuses
}

// getApplicationType retrieves the application type from catalog metadata.
func (s *ApplicationServiceBase) getApplicationType(catalogID string, deploymentType models.DeploymentType) (string, error) {
	if deploymentType == models.DeploymentTypeArchitectures {
		arch, err := s.Provider.LoadArchitecture(catalogID)
		if err != nil {
			return "", fmt.Errorf("failed to load architecture metadata: %w", err)
		}

		return arch.Name, nil
	}

	// For services
	service, err := s.Provider.LoadService(catalogID)
	if err != nil {
		return "", fmt.Errorf("failed to load service metadata: %w", err)
	}

	return service.Name, nil
}

// UpdateApplication updates the display name of an existing application.
func (s *ApplicationServiceBase) UpdateApplication(ctx context.Context, id uuid.UUID, userID, newName string) (*types.Application, error) {
	existingApp, err := s.AppRepo.GetByName(ctx, newName)
	if err != nil {
		return nil, fmt.Errorf("failed to check for existing application: %w", err)
	}
	if existingApp != nil {
		// Application with this name already exists - return conflict error
		return nil, &ValidationError{
			Code:    http.StatusConflict,
			Message: fmt.Sprintf(ErrMsgApplicationNameExists, newName),
		}
	}

	if _, err := LoadAppWithOwnership(ctx, s.AppRepo, id, userID); err != nil {
		return nil, err
	}

	err = s.AppRepo.UpdateDeploymentName(ctx, id, newName)
	if err != nil {
		return nil, fmt.Errorf("failed to update name: %w", err)
	}
	updatedApp, err := s.AppRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch updated application %w", err)
	}
	if updatedApp == nil {
		return nil, &ValidationError{
			Code:    http.StatusNotFound,
			Message: ErrMsgApplicationNotFound,
		}
	}

	appData, err := s.buildApplication(ctx, *updatedApp)
	if err != nil {
		return nil, err
	}

	return &appData, nil
}

// GetApplicationByID retrieves application details by ID including all services and components.
func (s *ApplicationServiceBase) GetApplicationByID(ctx context.Context, id uuid.UUID) (*types.Application, error) {
	// Fetch application from database
	app, err := s.AppRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get application: %w", err)
	}
	if app == nil {
		return nil, &ValidationError{
			Code:    http.StatusNotFound,
			Message: ErrMsgApplicationNotFound,
		}
	}
	// Build complete response with services and components
	return s.buildGetApplicationResponse(ctx, app)
}

// buildGetApplicationResponse constructs the application response with type info and nested services.
func (s *ApplicationServiceBase) buildGetApplicationResponse(ctx context.Context, app *models.Application) (*types.Application, error) {
	// Get application type display name from catalog metadata
	typeName, err := s.getApplicationType(app.CatalogID, app.DeploymentType)
	if err != nil {
		return nil, fmt.Errorf("failed to get application type for catalog_id '%s': %w", app.CatalogID, err)
	}
	// Build base application response
	appresponse := &types.Application{
		ID:             app.ID.String(),
		Name:           app.Name,
		CatalogID:      app.CatalogID,
		DeploymentType: string(app.DeploymentType),
		Type:           typeName,
		Status:         string(app.Status),
		Message:        app.Message,
		Version:        app.Version,
		CreatedAt:      app.CreatedAt.Format(constants.RFC3339WithTimezone),
		UpdatedAt:      app.UpdatedAt.Format(constants.RFC3339WithTimezone),
	}

	if app.WorkerID == nil {
		return nil, fmt.Errorf("application %s has no worker_id", app.ID)
	}

	worker, err := s.buildWorkerInfo(ctx, *app.WorkerID)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve worker for application %s: %w", app.ID, err)
	}

	appresponse.Worker = worker

	// Load services with their components if present
	if len(app.Services) > 0 {
		appresponse.Services, err = s.loadApplicationServices(ctx, app.Services)
		if err != nil {
			return nil, fmt.Errorf("failed to get application services: %w", err)
		}
	}

	return appresponse, nil
}

// loadApplicationServices transforms service models to API response objects with components and model connectors.
func (s *ApplicationServiceBase) loadApplicationServices(ctx context.Context, services []models.Service) ([]types.ApplicationService, error) {
	allComponents, err := s.Provider.ListComponents()
	if err != nil {
		return nil, fmt.Errorf("failed to load component type metadata: %w", err)
	}

	modelCatalog := modelhelpers.New(s.Provider)
	providers := modelCatalog.ProviderNames()
	componentTypes := modelCatalog.ComponentTypeInfos()

	appServices := []types.ApplicationService{}
	for _, service := range services {
		// Build application service response
		serviceDisplayName := service.CatalogID
		if service, err := s.Provider.LoadService(service.CatalogID); err == nil && service.Name != "" {
			serviceDisplayName = service.Name
		}

		appService := types.ApplicationService{
			ID:        service.ID.String(),
			Type:      serviceDisplayName,
			CatalogID: service.CatalogID,
			Endpoints: service.Endpoints,
			Version:   service.Version,
			Status:    string(service.Status),
			CreatedAt: service.CreatedAt.Format(constants.RFC3339WithTimezone),
			UpdatedAt: service.UpdatedAt.Format(constants.RFC3339WithTimezone),
		}

		// Get all dependencies for this service
		serviceDependencies, err := s.ServiceDependencyRepo.GetDependenciesByServiceID(ctx, service.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to get application dependencies: %w", err)
		}

		// Load component details from dependencies
		appService.Components, err = s.loadServiceComponents(ctx, serviceDependencies, allComponents)
		if err != nil {
			return nil, err
		}

		appService.Connectors, err = s.loadServiceConnectors(ctx, serviceDependencies, providers, componentTypes)
		if err != nil {
			return nil, err
		}
		appServices = append(appServices, appService)
	}

	return appServices, nil
}

// loadServiceComponents extracts component details from service dependencies.
func (s *ApplicationServiceBase) loadServiceComponents(ctx context.Context, sd []models.ServiceDependency, allComponents []types.Component) ([]types.ServiceComponentResp, error) {
	components := []types.ServiceComponentResp{}
	for _, dependency := range sd {
		// Only process component-type dependencies
		if dependency.DependencyType != models.DependencyTypeComponent {
			continue
		}

		resp, err := s.buildServiceComponentResp(ctx, dependency.DependencyID, allComponents)
		if err != nil {
			return nil, err
		}
		if resp == nil {
			continue
		}
		components = append(components, *resp)
	}

	return components, nil
}

// buildServiceComponentResp builds the response object for a component dependency.
// Returns nil (without error) when the component no longer exists.
func (s *ApplicationServiceBase) buildServiceComponentResp(ctx context.Context, componentID uuid.UUID, allComponents []types.Component) (*types.ServiceComponentResp, error) {
	// Fetch component details from database
	component, err := s.ComponentRepo.GetByID(ctx, componentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get component: %w", err)
	}
	if component == nil {
		return nil, nil
	}

	// Get provider name from catalog metadata using existing LoadComponent helper
	componentMetadata, err := s.Provider.LoadComponent(component.Type, component.Provider)
	if err != nil {
		return nil, fmt.Errorf("failed to load component metadata for %s/%s: %w", component.Type, component.Provider, err)
	}

	componentType, err := s.resolveComponentType(component.Type, componentMetadata, allComponents)
	if err != nil {
		return nil, err
	}

	providerName := component.Provider // Default to provider ID
	if componentMetadata != nil && componentMetadata.Name != "" {
		providerName = componentMetadata.Name
	}

	return &types.ServiceComponentResp{
		ID:            component.ID.String(),
		Name:          component.Name,
		Type:          component.Type,
		ComponentType: componentType,
		Provider: types.ProviderInfo{
			ID:   component.Provider,
			Name: providerName,
		},
		Status:   string(component.Status),
		Message:  component.Message,
		Metadata: component.Metadata,
	}, nil
}

// resolveComponentType returns the component type info with ID and display names populated.
func (s *ApplicationServiceBase) resolveComponentType(typeID string, componentMetadata *types.Component, allComponents []types.Component) (types.ComponentType, error) {
	var componentType types.ComponentType
	if componentMetadata != nil {
		componentType = componentMetadata.ComponentType
	}
	if componentType.ID == "" {
		componentType.ID = typeID
	}
	if componentType.Name == "" || componentType.ShortName == "" {
		catalogmodels.SetComponentTypeNames(&componentType, allComponents)
	}

	return componentType, nil
}

// loadServiceConnectors returns model connectors referenced by a service's dependencies.
func (s *ApplicationServiceBase) loadServiceConnectors(ctx context.Context, dependencies []models.ServiceDependency, providers map[string]string, componentTypes map[string]types.ComponentType) ([]types.ServiceComponentResp, error) {
	connectorIDs := make([]uuid.UUID, 0, len(dependencies))
	for _, dependency := range dependencies {
		if dependency.DependencyType == models.DependencyTypeConnector {
			connectorIDs = append(connectorIDs, dependency.DependencyID)
		}
	}

	connectors := make([]types.ServiceComponentResp, 0, len(connectorIDs))
	if len(connectorIDs) == 0 {
		return connectors, nil
	}
	if s.ConnectorRepo == nil {
		return connectors, nil
	}

	connectorByID, err := s.ConnectorRepo.GetByIDs(ctx, connectorIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to load model connectors: %w", err)
	}

	for _, id := range connectorIDs {
		connector, ok := connectorByID[id]
		if !ok || connector.Type != string(constants.ConnectorTypeModels) {
			// Connectors not found in the DB or not of type models are intentionally skipped
			logger.DebugfCtx(ctx, "Connector %s not found or is not of type models; skipping", id)

			continue
		}
		connectors = append(connectors, modelhelpers.ToServiceConnectorResp(connector, providers, componentTypes))
	}

	return connectors, nil
}

// filterComponentMetadata filters component parameters to exclude sensitive data.
func (s *ApplicationServiceBase) filterComponentMetadata(ctx context.Context, provider *catalog.CatalogProvider, componentType, providerID string, params map[string]any) (map[string]any, error) {
	if params == nil {
		return nil, nil
	}

	// Load component schema to determine which fields are sensitive
	schema, err := provider.GetComponentProviderParams(ctx, componentType, providerID)
	if err != nil {
		return nil, fmt.Errorf("failed to load schema for component %s/%s: %w", componentType, providerID, err)
	}

	// Extract properties from schema
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("schema for component %s/%s has no properties", componentType, providerID)
	}

	// Filter out sensitive fields recursively
	metadata, err := s.filterSensitiveFields(ctx, params, properties)
	if err != nil {
		return nil, fmt.Errorf("failed to filter sensitive fields: %w", err)
	}

	return metadata, nil
}

// filterSensitiveFields recursively filters out sensitive fields from params based on schema properties.
func (s *ApplicationServiceBase) filterSensitiveFields(ctx context.Context, params map[string]any, properties map[string]any) (map[string]any, error) {
	metadata := make(map[string]any)

	for key, value := range params {
		// Check if this field exists in the schema
		fieldSchema, exists := properties[key].(map[string]any)
		if !exists {
			// If field not in schema, skip it (don't include in metadata)
			continue
		}

		// Check if field is marked as sensitive (format: "password")
		if format, hasFormat := fieldSchema["format"].(string); hasFormat && format == "password" {
			logger.DebugfCtx(ctx, "Excluding sensitive field '%s' from component metadata", key)

			continue
		}

		// Handle nested objects recursively
		if valueMap, isMap := value.(map[string]any); isMap {
			// Check if the field schema has nested properties
			if nestedProps, hasNestedProps := fieldSchema["properties"].(map[string]any); hasNestedProps {
				// Recursively filter nested object
				filteredNested, err := s.filterSensitiveFields(ctx, valueMap, nestedProps)
				if err != nil {
					return nil, fmt.Errorf("failed to filter nested field '%s': %w", key, err)
				}
				metadata[key] = filteredNested

				continue
			}
		}

		// Include non-sensitive fields
		metadata[key] = value
	}

	return metadata, nil
}

// InsertDeploymentRecords inserts all database records for the deployment plan.
// This includes: application, services, components (new ones), and service dependencies.
func (s *ApplicationServiceBase) InsertDeploymentRecords(
	ctx context.Context,
	plan *deployment.DeploymentPlan,
	createdBy string,
) error {
	workerID, err := s.resolveWorkerID(plan)
	if err != nil {
		return err
	}

	// 1. Insert application record
	if err := s.insertApplicationRecord(ctx, plan, createdBy, workerID); err != nil {
		return err
	}

	// 2. Insert component records
	componentIDMap, err := s.insertComponentRecords(ctx, plan, createdBy, workerID)
	if err != nil {
		return err
	}

	// 3. Insert service records and their dependencies
	if err := s.insertServiceRecords(ctx, plan, componentIDMap); err != nil {
		return err
	}

	return nil
}

// resolveWorkerID returns the database ID of the worker the plan deploys to.
// Every deployment goes through a worker (the local worker is used for local deployments).
// WorkerName is always set by the CLI since the --worker flag defaults to workerconstants.LocalWorkerName.
func (s *ApplicationServiceBase) resolveWorkerID(plan *deployment.DeploymentPlan) (*uuid.UUID, error) {
	if plan.WorkerName == "" {
		return nil, fmt.Errorf("worker name is required for application deployment; use --worker to specify a worker (default: %q)", workerconstants.LocalWorkerName)
	}

	dbID, ok := s.Workers.ID(plan.WorkerName)
	if !ok {
		return nil, fmt.Errorf("worker %q is not registered or not connected; run 'worker join' first", plan.WorkerName)
	}

	return &dbID, nil
}

// insertApplicationRecord inserts the application record into the database.
func (s *ApplicationServiceBase) insertApplicationRecord(
	ctx context.Context,
	plan *deployment.DeploymentPlan,
	createdBy string,
	workerID *uuid.UUID,
) error {
	app := &models.Application{
		ID:             plan.ApplicationID,
		Name:           plan.ApplicationName,
		CatalogID:      plan.CatalogID,
		DeploymentType: catalogutils.GetDeploymentType(plan.IsArchitecture),
		Status:         models.ApplicationStatusDownloading,
		Message:        "Initializing deployment",
		Version:        plan.Version,
		CreatedBy:      createdBy,
		WorkerID:       workerID,
	}

	if err := s.AppRepo.Insert(ctx, app); err != nil {
		return fmt.Errorf("failed to insert application: %w", err)
	}

	return nil
}

// insertComponentRecords inserts component records and returns a map of component hashes to UUIDs.
func (s *ApplicationServiceBase) insertComponentRecords(
	ctx context.Context,
	plan *deployment.DeploymentPlan,
	createdBy string,
	workerID *uuid.UUID,
) (map[string]uuid.UUID, error) {
	componentIDMap := make(map[string]uuid.UUID)
	scopedProvider, err := s.Provider.WithRuntime(plan.RuntimeType)
	if err != nil {
		return nil, fmt.Errorf("failed to scope catalog provider for runtime %q: %w", plan.RuntimeType, err)
	}

	for hash, comp := range plan.Components {
		// A model is recorded by the model service, and one that already runs has its own row.
		if comp.IsModel() {
			if err := s.recordModelComponent(ctx, comp); err != nil {
				return nil, fmt.Errorf("failed to record model component %s: %w", hash, err)
			}

			componentIDMap[hash] = comp.DatabaseID

			continue
		}

		instanceUUID := uuid.New()

		// Filter metadata to exclude sensitive data based on schema
		metadata, err := s.filterComponentMetadata(ctx, scopedProvider, comp.ComponentType, comp.ProviderID, comp.Params)
		if err != nil {
			return nil, fmt.Errorf("failed to filter component metadata for %s: %w", hash, err)
		}

		component := &models.Component{
			ID:        instanceUUID,
			Name:      modelhelpers.ComponentName(plan.ApplicationName, instanceUUID),
			Type:      comp.ComponentType,
			Provider:  comp.ProviderID,
			Status:    models.ComponentStatusInitializing,
			Version:   comp.Version,
			Metadata:  metadata,
			CreatedBy: createdBy,
			WorkerID:  workerID,
		}

		if err := s.ComponentRepo.Insert(ctx, component); err != nil {
			return nil, fmt.Errorf("failed to insert component %s: %w", hash, err)
		}

		componentIDMap[hash] = instanceUUID
		comp.DatabaseID = instanceUUID
	}

	return componentIDMap, nil
}

// recordModelComponent is the record phase of a model component: the model service inserts the
// row of a model to deploy, as Downloading. A model that already runs is only referenced.
func (s *ApplicationServiceBase) recordModelComponent(ctx context.Context, comp *deployment.ComponentPlan) error {
	if comp.PreDeployed {
		return nil
	}

	return s.Models.RecordLocalModel(ctx, comp.Model)
}

// insertServiceRecords inserts service records and their dependencies.
func (s *ApplicationServiceBase) insertServiceRecords(
	ctx context.Context,
	plan *deployment.DeploymentPlan,
	componentIDMap map[string]uuid.UUID,
) error {
	for serviceID, svc := range plan.Services {
		service := &models.Service{
			ID:        uuid.Nil,
			AppID:     plan.ApplicationID,
			CatalogID: svc.CatalogID,
			Status:    models.ServiceStatusInitializing,
			Version:   svc.Version,
		}

		if err := s.ServiceRepo.Insert(ctx, service); err != nil {
			return fmt.Errorf("failed to insert service %s: %w", serviceID, err)
		}

		svc.DatabaseID = service.ID

		if err := s.insertServiceDependencies(ctx, service.ID, svc.ComponentRefs, componentIDMap, plan.Components); err != nil {
			return err
		}
	}

	return nil
}

// insertServiceDependencies inserts dependencies between services and components. A remote model
// is not a component: its service depends on the connector it was registered as.
func (s *ApplicationServiceBase) insertServiceDependencies(
	ctx context.Context,
	serviceID uuid.UUID,
	componentRefs []string,
	componentIDMap map[string]uuid.UUID,
	components map[string]*deployment.ComponentPlan,
) error {
	for _, compHash := range componentRefs {
		componentID, exists := componentIDMap[compHash]
		if !exists {
			return fmt.Errorf("component hash %s not found in component map", compHash)
		}

		dependencyType := models.DependencyTypeComponent
		if components[compHash].Remote {
			dependencyType = models.DependencyTypeConnector
		}

		dependency := &models.ServiceDependency{
			ServiceID:      serviceID,
			DependencyID:   componentID,
			DependencyType: dependencyType,
		}

		if err := s.ServiceDependencyRepo.AddDependency(ctx, dependency); err != nil {
			return fmt.Errorf("failed to add service dependency: %w", err)
		}
	}

	return nil
}

// ListApplications retrieves a paginated list of applications with filters.
func (s *ApplicationServiceBase) ListApplications(ctx context.Context, req ListApplicationsRequest) (*types.ApplicationListResponse, error) {
	if req.Page < 1 {
		return nil, fmt.Errorf("page must be greater than 0")
	}
	if req.PageSize < 1 {
		return nil, fmt.Errorf("pageSize must be greater than 0")
	}

	filters := &dbrepo.ApplicationFilters{
		DeploymentType: req.DeploymentType,
		CatalogID:      req.CatalogID,
		Search:         req.Search,
		CreatedBy:      req.CreatedBy,
		Limit:          req.PageSize,
		Offset:         (req.Page - 1) * req.PageSize,
	}

	totalCount, err := s.AppRepo.GetCount(ctx, filters)
	if err != nil {
		return nil, fmt.Errorf("failed to get application count: %w", err)
	}

	applications, err := s.AppRepo.GetAll(ctx, filters)
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve applications: %w", err)
	}

	apps := make([]types.Application, 0, len(applications))
	for _, app := range applications {
		appData, err := s.buildApplication(ctx, app)
		if err != nil {
			return nil, err
		}

		apps = append(apps, appData)
	}

	return &types.ApplicationListResponse{
		Data:       apps,
		Pagination: types.NewPaginationMetadata(req.Page, req.PageSize, totalCount),
	}, nil
}

// CreateApplication validates, plans, persists, and asynchronously deploys a new application
// for the given runtime type.
func (s *ApplicationServiceBase) CreateApplication(ctx context.Context, req apimodels.CreateApplicationRequest) (*apimodels.CreateApplicationResponse, error) {
	effectiveRuntimeType, err := s.resolveRuntimeForCreateApplication(ctx, &req)
	if err != nil {
		return nil, err
	}

	if err := s.validateCreateApplicationRequest(ctx, req, effectiveRuntimeType); err != nil {
		return nil, err
	}

	runtimeScopedPlanner, err := s.DeploymentPlanner.WithRuntime(effectiveRuntimeType)
	if err != nil {
		return nil, fmt.Errorf("failed to scope deployment planner for runtime %q: %w", effectiveRuntimeType, err)
	}

	plan, err := s.createDeploymentPlan(ctx, runtimeScopedPlanner, req)
	if err != nil {
		return nil, err
	}

	if err := s.InsertDeploymentRecords(ctx, plan, req.CreatedBy); err != nil {
		return nil, fmt.Errorf("failed to insert deployment records: %w", err)
	}

	deployCtx := s.prepareCreateDeploymentContext(ctx, plan.ApplicationID)
	go s.executeDeploymentAsync(deployCtx, plan, req)

	return &apimodels.CreateApplicationResponse{ID: plan.ApplicationID.String()}, nil
}

func (s *ApplicationServiceBase) resolveRuntimeForCreateApplication(ctx context.Context, req *apimodels.CreateApplicationRequest) (string, error) {
	if req.WorkerName == "" {
		req.WorkerName = workerconstants.LocalWorkerName
	}

	return s.Workers.RuntimeType(ctx, req.WorkerName)
}

func (s *ApplicationServiceBase) validateCreateApplicationRequest(
	ctx context.Context,
	req apimodels.CreateApplicationRequest,
	runtimeType string,
) error {
	existingApp, err := s.AppRepo.GetByName(ctx, req.Name)
	if err != nil {
		return fmt.Errorf("failed to check for existing application: %w", err)
	}
	if existingApp != nil {
		return &ValidationError{
			Code:    http.StatusConflict,
			Message: fmt.Sprintf(ErrMsgApplicationNameExists, req.Name),
		}
	}

	scopedProvider, err := s.Provider.WithRuntime(runtimeType)
	if err != nil {
		return fmt.Errorf("failed to scope catalog provider for runtime %q: %w", runtimeType, err)
	}

	requestValidator := validators.NewApplicationValidator(scopedProvider).WithConnectorRepo(s.Validator.ConnectorRepo())
	if err := requestValidator.ValidateDeploymentRequest(ctx, req); err != nil {
		return err
	}

	return nil
}

func (s *ApplicationServiceBase) createDeploymentPlan(
	ctx context.Context,
	planner *deployment.DeploymentPlanner,
	req apimodels.CreateApplicationRequest,
) (*deployment.DeploymentPlan, error) {
	plan, err := planner.PlanDeployment(ctx, req)
	if err != nil {
		// A validation error carries the HTTP status to return, so it must stay a *ValidationError.
		var validationErr *ValidationError
		if errors.As(err, &validationErr) {
			return nil, validationErr
		}

		return nil, fmt.Errorf("failed to create deployment plan: %w", err)
	}

	return plan, nil
}

func (s *ApplicationServiceBase) prepareCreateDeploymentContext(ctx context.Context, applicationID uuid.UUID) context.Context {
	// Build the deployment context before launching the goroutine so Register is
	// called synchronously and cancellation cannot race with registration.
	deployCtx := context.Background()
	if id, ok := ctx.Value(logger.RequestIDKey).(string); ok && id != "" {
		deployCtx = context.WithValue(deployCtx, logger.RequestIDKey, id)
	}

	if s.DeploymentRegistry != nil {
		deployCtx = s.DeploymentRegistry.Register(deployCtx, applicationID)
	}

	return deployCtx
}

// executeDeploymentAsync runs the deployment in a background goroutine.
// deployCtx is already derived and registered with the DeploymentRegistry by the caller.
func (s *ApplicationServiceBase) executeDeploymentAsync(deployCtx context.Context, plan *deployment.DeploymentPlan, req apimodels.CreateApplicationRequest) {
	ctx := deployCtx

	// Deregister on any exit path — success, error, or panic.
	if s.DeploymentRegistry != nil {
		defer s.DeploymentRegistry.Deregister(plan.ApplicationID)
	}

	defer func() {
		if r := recover(); r != nil {
			logger.ErrorfCtx(ctx, "Panic recovered in deployment goroutine for application %s: %v", plan.ApplicationName, r)

			errMsg := fmt.Sprintf("Deployment panic: %v", r)
			if updateErr := catalogutils.UpdateApplicationStatus(ctx, s.AppRepo, plan.ApplicationID.String(), models.ApplicationStatusError, errMsg); updateErr != nil {
				logger.ErrorfCtx(ctx, "Failed to update application status after panic: %v", updateErr)
			}
		}
	}()

	err := s.DeploymentExecutor.ExecuteWithPlan(ctx, plan, req)
	if err != nil {
		// Context cancelled — deletion is in charge of status, exit silently.
		if ctx.Err() != nil {
			logger.InfofCtx(ctx, "Deployment cancelled for application %s (deletion in progress)", plan.ApplicationName)

			return
		}

		logger.ErrorfCtx(ctx, "Deployment failed for application %s: %v", plan.ApplicationName, err)

		if updateErr := catalogutils.UpdateApplicationStatus(ctx, s.AppRepo, plan.ApplicationID.String(), models.ApplicationStatusError, err.Error()); updateErr != nil {
			logger.ErrorfCtx(ctx, "Failed to update application status to Error: %v", updateErr)
		}

		return
	}

	logger.InfolnCtx(ctx, fmt.Sprintf("Deployment completed successfully for application %s", plan.ApplicationName))

	// Post-deploy connector attachment: once the application is Running, connect any
	// datasource connectors that were specified in the create request.
	// Failures here do NOT revert the Running status — the deployment succeeded; only
	// the connector attachment is partial. Errors are logged for operator visibility.
	s.attachConnectorsPostDeploy(ctx, plan.ApplicationID, req.CreatedBy, req.Services)
	logger.InfolnCtx(ctx, fmt.Sprintf("Post-deploy connector attachment completed for application %s", plan.ApplicationName))
}

// attachConnectorsPostDeploy calls ConnectDatasourcesToApplication with all unique connector
// UUIDs found in the create request's service connector refs. It is a best-effort operation:
// failures are logged but do not affect the application's Running status. No-op when
// DatasourceService is nil or when no service in the request carries connector refs.
func (s *ApplicationServiceBase) attachConnectorsPostDeploy(ctx context.Context, applicationID uuid.UUID, userID string, services []apimodels.Service) {
	if s.DatasourceService == nil {
		logger.WarningfCtx(ctx, "DatasourceService is nil; skipping post-deploy connector attachment for application %s", applicationID)

		return
	}

	datasourceIDs := collectDatasourceIDs(ctx, services)
	if len(datasourceIDs) == 0 {
		logger.WarningfCtx(ctx, "No datasource IDs collected; skipping post-deploy connector attachment for application %s", applicationID)

		return
	}

	// Datasources selected at app creation are always attached; allow_connect only restricts the connect API.
	resp, err := s.DatasourceService.ConnectDatasourcesToApplication(ctx, applicationID, userID, datasourceIDs, types.SkipAllowConnect, collectServiceParams(services))
	if err != nil {
		logger.ErrorfCtx(ctx, "post-deploy connector attachment failed for application %s: %v", applicationID, err)

		return
	}

	logConnectErrors(ctx, applicationID, resp)
}

// collectDatasourceIDs returns a deduplicated slice of datasource connector UUIDs from all
// service connector refs in the create request. Other connector types (e.g. remote models) are
// linked at deployment and are not datasources. The same connector ID may appear across multiple
// services; ConnectDatasourcesToApplication resolves eligible services internally, so each
// unique ID needs to be passed only once.
func collectDatasourceIDs(ctx context.Context, services []apimodels.Service) []uuid.UUID {
	seen := make(map[uuid.UUID]bool)
	var ids []uuid.UUID

	for _, svc := range services {
		for _, ref := range svc.Connectors {
			if ref.Type != constants.ConnectorTypeDatasource {
				continue
			}

			id, err := uuid.Parse(ref.ID)
			if err != nil {
				// Should not happen — ValidateConnectorRefs already validated UUIDs.
				logger.WarningfCtx(ctx, "skipping unparseable connector ref ID %q: %v", ref.ID, err)

				continue
			}

			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}

	return ids
}

// collectServiceParams returns the deploy-time params of each service in the create request,
// keyed by service catalog ID. Services without params are omitted.
func collectServiceParams(services []apimodels.Service) apimodels.ServiceParams {
	params := make(apimodels.ServiceParams, len(services))

	for _, svc := range services {
		if len(svc.Params) > 0 {
			params[svc.CatalogID] = svc.Params
		}
	}

	return params
}

// logConnectErrors logs any per-datasource failures returned by ConnectDatasourcesToApplication.
func logConnectErrors(ctx context.Context, applicationID uuid.UUID, resp *apimodels.ConnectDatasourcesResponse) {
	if resp == nil || len(resp.Errors) == 0 {
		return
	}

	for _, connErr := range resp.Errors {
		logger.ErrorfCtx(ctx, "post-deploy connector %s failed for application %s: %s",
			connErr.DatasourceID, applicationID, connErr.Error)
	}
}

// GetApplicationResources retrieves CPU, memory, and Spyre-card usage for an application.
func (s *ApplicationServiceBase) GetApplicationResources(ctx context.Context, id uuid.UUID) (*types.ApplicationResourcesResponse, error) {
	app, err := s.AppRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get application: %w", err)
	}
	if app == nil {
		return nil, &ValidationError{
			Code:    http.StatusNotFound,
			Message: ErrMsgApplicationNotFound,
		}
	}

	runtimeClient, err := s.createRuntime(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("failed to create runtime client: %w", err)
	}

	resourceTotals, err := s.collectResources(ctx, app, runtimeClient, s.Provider)
	if err != nil {
		return nil, fmt.Errorf("failed to collect application resources: %w", err)
	}

	return resourceTotals.Response(), nil
}

func (s *ApplicationServiceBase) collectResources(
	ctx context.Context,
	app *models.Application,
	runtimeClient runtime.Runtime,
	catalogProvider *catalog.CatalogProvider,
) (*catalogutils.ResourceTotals, error) {
	totals := catalogutils.NewResourceTotals()
	countedComponents := make(map[uuid.UUID]bool)

	for _, service := range app.Services {
		if err := s.processServiceResources(ctx, service, runtimeClient, catalogProvider, totals, countedComponents); err != nil {
			return nil, fmt.Errorf("failed to process service %s resources: %w", service.ID, err)
		}
	}

	return totals, nil
}

func (s *ApplicationServiceBase) processServiceResources(
	ctx context.Context,
	service models.Service,
	runtimeClient runtime.Runtime,
	catalogProvider *catalog.CatalogProvider,
	totals *catalogutils.ResourceTotals,
	countedComponents map[uuid.UUID]bool,
) error {
	if err := s.addServiceResources(ctx, service, catalogProvider, runtimeClient, totals); err != nil {
		return fmt.Errorf("failed to get service allocated resources: %w", err)
	}

	if err := s.addComponentResources(ctx, service.ID, catalogProvider, runtimeClient, totals, countedComponents); err != nil {
		return fmt.Errorf("failed to get component allocated resources: %w", err)
	}

	return nil
}

func (s *ApplicationServiceBase) addServiceResources(
	ctx context.Context,
	service models.Service,
	catalogProvider *catalog.CatalogProvider,
	runtimeClient runtime.Runtime,
	totals *catalogutils.ResourceTotals,
) error {
	scopedProvider, err := catalogProvider.WithRuntime(runtimeClient.Type().String())
	if err != nil {
		return fmt.Errorf("failed to scope catalog provider for runtime %q: %w", runtimeClient.Type().String(), err)
	}

	runtimeMetadata, err := scopedProvider.LoadServiceRuntimeMetadata(service.CatalogID)
	if err != nil {
		return fmt.Errorf("failed to load service runtime metadata for catalog ID %s: %w", service.CatalogID, err)
	}

	totals.AddAllocated(runtimeMetadata)

	if err := totals.AddUsedByTemplateID(ctx, runtimeClient, service.ID.String()); err != nil {
		return fmt.Errorf("failed to get service used resources: %w", err)
	}

	return nil
}

func (s *ApplicationServiceBase) addComponentResources(
	ctx context.Context,
	serviceID uuid.UUID,
	catalogProvider *catalog.CatalogProvider,
	runtimeClient runtime.Runtime,
	totals *catalogutils.ResourceTotals,
	countedComponents map[uuid.UUID]bool,
) error {
	dependencies, err := s.ServiceDependencyRepo.GetDependenciesByServiceID(ctx, serviceID)
	if err != nil {
		return fmt.Errorf("failed to get dependencies for service %s: %w", serviceID, err)
	}

	for _, dep := range dependencies {
		if dep.DependencyType != models.DependencyTypeComponent || countedComponents[dep.DependencyID] {
			continue
		}

		if err := s.processComponentResources(ctx, dep.DependencyID, catalogProvider, runtimeClient, totals); err != nil {
			return err
		}

		countedComponents[dep.DependencyID] = true
	}

	return nil
}

func (s *ApplicationServiceBase) processComponentResources(
	ctx context.Context,
	componentID uuid.UUID,
	catalogProvider *catalog.CatalogProvider,
	runtimeClient runtime.Runtime,
	totals *catalogutils.ResourceTotals,
) error {
	component, err := s.ComponentRepo.GetByID(ctx, componentID)
	if err != nil {
		return fmt.Errorf("failed to get component %s: %w", componentID, err)
	}

	componentRuntime, err := s.componentRuntime(ctx, component, catalogProvider, runtimeClient)
	if err != nil {
		return err
	}

	if err := totals.AddComponent(ctx, componentRuntime, catalogProvider, component.Type, component.Provider, component.ID.String()); err != nil {
		return fmt.Errorf("failed to get component resources for %s: %w", component.ID, err)
	}

	return nil
}

// componentRuntime returns the runtime a component's pods run on. Most components run next to the
// application, so appRuntime is used. A model can be shared by applications and deployed on another
// worker, in the models namespace rather than the application's, so it is reached through its own
// worker, as the models API does; otherwise its usage and accelerators would be missing.
func (s *ApplicationServiceBase) componentRuntime(
	ctx context.Context,
	component *models.Component,
	catalogProvider *catalog.CatalogProvider,
	appRuntime runtime.Runtime,
) (runtime.Runtime, error) {
	if component.WorkerID == nil || !slices.Contains(modelhelpers.New(catalogProvider).ComponentTypes(), component.Type) {
		return appRuntime, nil
	}

	workerName, _, err := s.Workers.Info(ctx, *component.WorkerID)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve worker of model %s: %w", component.ID, err)
	}

	rt, err := s.Workers.NewRuntime(ctx, workerName, catalogutils.ModelsNamespace())
	if err != nil {
		return nil, fmt.Errorf("failed to create runtime for model %s on worker %q: %w", component.ID, workerName, err)
	}

	return rt, nil
}

// ApplicationsPs returns runtime pod/container status for an application by querying the configured runtime.
func (s *ApplicationServiceBase) ApplicationsPs(ctx context.Context, appID uuid.UUID) (*types.ApplicationPSResponse, error) {
	app, err := s.AppRepo.GetByID(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("failed to get application: %w", err)
	}
	if app == nil {
		return nil, &ValidationError{
			Code:    http.StatusNotFound,
			Message: ErrMsgApplicationNotFound,
		}
	}

	logger.InfofCtx(ctx, "Starting application ps for application ID: %s, name: %s", appID.String(), app.Name)

	rt, err := s.createRuntime(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("failed to init runtime client: %w", err)
	}

	servicePods := s.collectServicePods(ctx, rt, app.Services)

	if app.WorkerID == nil {
		return nil, fmt.Errorf("application %s has no worker_id", app.ID)
	}

	workerInfo, err := s.buildWorkerInfo(ctx, *app.WorkerID)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve worker for application %s: %w", app.ID, err)
	}

	componentPods, err := s.collectComponentPods(ctx, rt, workerInfo, app.Services)
	if err != nil {
		return nil, fmt.Errorf("failed to collect component pods: %w", err)
	}

	psResp := &types.ApplicationPSResponse{
		ID:           app.ID.String(),
		Name:         app.Name,
		RuntimeType:  workerInfo.RuntimeType,
		WorkerName:   workerInfo.Name,
		Services:     servicePods,
		Components:   componentPods,
		RemoteModels: s.collectRemoteModels(ctx, app.Services),
	}

	// Namespace is only meaningful for OpenShift workers
	if runtimeTypes.RuntimeType(workerInfo.RuntimeType) == runtimeTypes.RuntimeTypeOpenShift {
		psResp.Namespace = catalogutils.AppNamespace(app.ID)
	}

	return psResp, nil
}

func (s *ApplicationServiceBase) collectServicePods(
	ctx context.Context,
	rt runtime.Runtime,
	services []models.Service,
) []types.Pod {
	servicePods := make([]types.Pod, 0, len(services))

	for _, service := range services {
		pod, err := loadApplicationPods(ctx, rt, service.ID.String())
		if err != nil {
			logger.ErrorfCtx(ctx, "failed to load service pod for service %s: %v", service.ID, err)

			continue
		}
		servicePods = append(servicePods, pod...)
	}

	logger.InfofCtx(ctx, "Successfully collected %d service pods", len(servicePods))

	return servicePods
}

func (s *ApplicationServiceBase) collectComponentPods(
	ctx context.Context,
	rt runtime.Runtime,
	appWorker *types.ApplicationWorker,
	services []models.Service,
) ([]types.Pod, error) {
	componentMap := make(map[string][]types.Pod)

	for _, service := range services {
		serviceDependencies, err := s.ServiceDependencyRepo.GetDependenciesByServiceID(ctx, service.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to get dependencies for service %s: %w", service.ID, err)
		}

		for _, dependency := range serviceDependencies {
			if dependency.DependencyType != models.DependencyTypeComponent {
				continue
			}

			componentID := dependency.DependencyID.String()

			if _, exists := componentMap[componentID]; exists {
				continue
			}

			componentRT, namespace, instanceName, err := s.componentPodContext(ctx, rt, appWorker, dependency.DependencyID)
			if err != nil {
				logger.ErrorfCtx(ctx, "failed to resolve component %s: %v", componentID, err)

				continue
			}

			componentPod, err := loadApplicationPods(ctx, componentRT, componentID)
			if err != nil {
				logger.ErrorfCtx(ctx, "failed to load component pod %s: %v", componentID, err)

				continue
			}
			for i := range componentPod {
				componentPod[i].Namespace = namespace
				componentPod[i].InstanceName = instanceName
			}

			componentMap[componentID] = componentPod
		}
	}

	componentPods := make([]types.Pod, 0, len(componentMap))
	for _, podDetails := range componentMap {
		componentPods = append(componentPods, podDetails...)
	}

	logger.InfofCtx(ctx, "Successfully collected %d unique component pods", len(componentPods))

	return componentPods, nil
}

// componentPodContext picks the runtime a component's pods are read from, the namespace to report for
// them and the component's instance name.
func (s *ApplicationServiceBase) componentPodContext(
	ctx context.Context,
	appRT runtime.Runtime,
	appWorker *types.ApplicationWorker,
	componentID uuid.UUID,
) (runtime.Runtime, string, string, error) {
	comp, err := s.ComponentRepo.GetByID(ctx, componentID)
	if err != nil || comp == nil {
		return nil, "", "", fmt.Errorf("failed to get component %s: %v", componentID, err)
	}

	if !s.Provider.IsModelComponentType(comp.Type) {
		return appRT, "", comp.Name, nil
	}

	workerName, runtimeType := appWorker.Name, appWorker.RuntimeType
	if comp.WorkerID != nil {
		workerName, runtimeType, err = s.Workers.Info(ctx, *comp.WorkerID)
		if err != nil || workerName == "" {
			return nil, "", "", fmt.Errorf("failed to resolve worker of model %s: %v", componentID, err)
		}
	}

	rt, err := s.Workers.NewRuntime(ctx, workerName, catalogutils.ModelsNamespace())
	if err != nil {
		return nil, "", "", fmt.Errorf("failed to create runtime for model %s on worker %q: %w", componentID, workerName, err)
	}

	namespace := ""
	if runtimeTypes.RuntimeType(runtimeType) == runtimeTypes.RuntimeTypeOpenShift {
		namespace = catalogutils.ModelsNamespace()
	}

	return rt, namespace, comp.Name, nil
}

// collectRemoteModels returns the status of the remote models the services use. A remote model is a
// connector dependency and has no pods. Connectors that are not models are skipped.
func (s *ApplicationServiceBase) collectRemoteModels(ctx context.Context, services []models.Service) []types.ModelPSResponse {
	remoteModels := []types.ModelPSResponse{}
	if s.Models == nil {
		return remoteModels
	}

	seen := make(map[uuid.UUID]bool)

	for _, service := range services {
		deps, err := s.ServiceDependencyRepo.GetDependenciesByServiceID(ctx, service.ID)
		if err != nil {
			logger.ErrorfCtx(ctx, "failed to get dependencies for service %s: %v", service.ID, err)

			continue
		}

		for _, dep := range deps {
			if dep.DependencyType != models.DependencyTypeConnector || seen[dep.DependencyID] {
				continue
			}

			seen[dep.DependencyID] = true

			// An empty owner skips the ownership check: the caller was already authorised for the application.
			ps, err := s.Models.GetModelPS(ctx, dep.DependencyID, "")
			if err != nil {
				logger.DebugfCtx(ctx, "connector %s is not a model, skipping in ps: %v", dep.DependencyID, err)

				continue
			}

			remoteModels = append(remoteModels, *ps)
		}
	}

	return remoteModels
}

func loadApplicationPods(ctx context.Context, rt runtime.Runtime, appID string) ([]types.Pod, error) {
	pods, err := catalogutils.LoadPods(ctx, rt, appID)
	if err != nil {
		return nil, err
	}
	if len(pods) == 0 {
		return nil, fmt.Errorf("no pod found with given id")
	}

	return pods, nil
}

// validateForDeletion fetches the application and validates that the requesting
// user owns it and it is not already being deleted. Returns the app model on success.
func (s *ApplicationServiceBase) validateForDeletion(ctx context.Context, id uuid.UUID, user string) (*models.Application, error) {
	app, err := LoadAppWithOwnership(ctx, s.AppRepo, id, user)
	if err != nil {
		return nil, err
	}
	if app.Status == models.ApplicationStatusDeleting {
		return nil, &ValidationError{Code: http.StatusConflict, Message: ErrMsgApplicationAlreadyDeleting}
	}

	return app, nil
}

func (s *ApplicationServiceBase) DeleteApplication(ctx context.Context, id uuid.UUID, user string, keepData bool) (*DeleteApplicationResponse, error) {
	app, err := s.validateForDeletion(ctx, id, user)
	if err != nil {
		return nil, err
	}

	// Resolve the runtime before cancelling or launching the goroutine so that
	// worker connectivity errors surface synchronously to the HTTP caller.
	rt, err := s.createRuntime(ctx, app)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve runtime for deletion: %w", err)
	}

	// Cancel any in-flight deployment before transitioning to Deleting.
	// No-op when DeploymentRegistry is nil (e.g. OpenShift stub).
	if s.DeploymentRegistry != nil {
		s.DeploymentRegistry.Cancel(id)
	}

	if err := catalogutils.UpdateApplicationStatus(ctx, s.AppRepo, id, models.ApplicationStatusDeleting, "Deleting deployment..."); err != nil {
		return nil, err
	}

	orphanedComponentIDs, err := s.identifyOrphanedComponents(ctx, id, app.Services)
	if err != nil {
		return nil, fmt.Errorf("failed to get application components: %w", err)
	}

	dependencyIDs, err := s.collectDependencyIDs(ctx, app.Services)
	if err != nil {
		return nil, fmt.Errorf("failed to get application dependencies: %w", err)
	}

	var requestID string
	if reqID, ok := ctx.Value(logger.RequestIDKey).(string); ok {
		requestID = reqID
	}

	deletionCtx := context.Background()
	if requestID != "" {
		deletionCtx = context.WithValue(deletionCtx, logger.RequestIDKey, requestID)
	}

	go s.executeDeletionAsync(deletionCtx, id, app.Services, orphanedComponentIDs, dependencyIDs, keepData, rt)

	return &DeleteApplicationResponse{
		ID:      id.String(),
		Status:  string(models.ApplicationStatusDeleting),
		Message: "Deletion initiated successfully",
	}, nil
}

func (s *ApplicationServiceBase) executeDeletionAsync(
	parentCtx context.Context,
	appID uuid.UUID,
	services []models.Service,
	orphanedComponentIDs []uuid.UUID,
	dependencyIDs []uuid.UUID,
	keepData bool,
	rt runtime.Runtime,
) {
	var requestID string
	if id, ok := parentCtx.Value(logger.RequestIDKey).(string); ok {
		requestID = id
	}

	ctx := context.Background()
	if requestID != "" {
		ctx = context.WithValue(ctx, logger.RequestIDKey, requestID)
	}
	defer func() {
		if r := recover(); r != nil {
			logger.ErrorfCtx(ctx, "Panic recovered in deletion goroutine for application %s: %v", appID, r)

			errMsg := fmt.Sprintf("Deletion panic: %v", r)
			if updateErr := catalogutils.UpdateApplicationStatus(ctx, s.AppRepo, appID.String(), models.ApplicationStatusError, errMsg); updateErr != nil {
				logger.ErrorfCtx(ctx, "Failed to update application status after panic: %v", updateErr)
			}
		}
	}()

	// The keys of the application's models go first, like the gateway entries of a deleted model:
	// they are not needed once the services are going. Revoking is repeatable, so a failure leaves
	// the application in Error and the delete can be retried.
	if err := s.revokeGatewayKeys(ctx, appID, dependencyIDs); err != nil {
		logger.ErrorfCtx(ctx, "Failed to revoke the model keys of application %s: %v", appID, err)

		if updateErr := catalogutils.UpdateApplicationStatus(ctx, s.AppRepo, appID.String(), models.ApplicationStatusError, fmt.Sprintf("failed to revoke model keys: %v", err)); updateErr != nil {
			logger.ErrorfCtx(ctx, "Failed to update application status to Error: %v", updateErr)
		}

		return
	}

	err := s.DeletionExecutor.Execute(ctx, appID, services, orphanedComponentIDs, keepData, rt)
	if err != nil {
		logger.ErrorfCtx(ctx, "Deletion failed for application %s: %v", appID.String(), err)

		if updateErr := catalogutils.UpdateApplicationStatus(ctx, s.AppRepo, appID.String(), models.ApplicationStatusError, err.Error()); updateErr != nil {
			logger.ErrorfCtx(ctx, "Failed to update application status to Error: %v", updateErr)
		}

		return
	}

	logger.InfolnCtx(ctx, fmt.Sprintf("Deletion completed successfully for application id '%s'", appID.String()))
}

// revokeGatewayKeys revokes the model gateway keys generated for the application at deploy time.
// It is a no-op without a model manager, as then no application has model keys.
func (s *ApplicationServiceBase) revokeGatewayKeys(ctx context.Context, appID uuid.UUID, dependencyIDs []uuid.UUID) error {
	if s.Models == nil {
		return nil
	}

	return s.Models.RevokeGatewayKeys(ctx, appID, dependencyIDs)
}

// collectDependencyIDs returns the IDs of the components and connectors the services depend on,
// each once.
func (s *ApplicationServiceBase) collectDependencyIDs(ctx context.Context, services []models.Service) ([]uuid.UUID, error) {
	seen := make(map[uuid.UUID]bool)

	var ids []uuid.UUID

	for _, svc := range services {
		deps, err := s.ServiceDependencyRepo.GetDependenciesByServiceID(ctx, svc.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to get dependencies for service %s: %w", svc.ID, err)
		}

		for _, dep := range deps {
			if !seen[dep.DependencyID] {
				seen[dep.DependencyID] = true
				ids = append(ids, dep.DependencyID)
			}
		}
	}

	return ids, nil
}

// identifyOrphanedComponents identifies components that will become orphaned after service deletion.
func (s *ApplicationServiceBase) identifyOrphanedComponents(ctx context.Context, appID uuid.UUID, services []models.Service) ([]uuid.UUID, error) {
	serviceIDs := s.buildServiceIDMap(services)

	componentCandidates, err := s.collectComponentCandidates(ctx, appID, services)
	if err != nil {
		return nil, err
	}

	return s.filterOrphanedComponents(ctx, componentCandidates, serviceIDs), nil
}

// buildServiceIDMap creates a map of service IDs for quick lookup.
func (s *ApplicationServiceBase) buildServiceIDMap(services []models.Service) map[uuid.UUID]bool {
	serviceIDs := make(map[uuid.UUID]bool, len(services))
	for _, svc := range services {
		serviceIDs[svc.ID] = true
	}

	return serviceIDs
}

func (s *ApplicationServiceBase) collectComponentCandidates(ctx context.Context, appID uuid.UUID, services []models.Service) (map[uuid.UUID]bool, error) {
	componentCandidates := make(map[uuid.UUID]bool)

	for _, svc := range services {
		deps, err := s.ServiceDependencyRepo.GetDependenciesByServiceID(ctx, svc.ID)
		if err != nil {
			logger.ErrorfCtx(ctx, "failed to get dependencies for service %s: %s", svc.ID, err)
			_ = catalogutils.UpdateApplicationStatus(ctx, s.AppRepo, appID, models.ApplicationStatusError, "failed to get service dependencies")

			return nil, err
		}

		for _, dep := range deps {
			if dep.DependencyType == models.DependencyTypeComponent {
				componentCandidates[dep.DependencyID] = true
			}
		}
	}

	return componentCandidates, nil
}

// filterOrphanedComponents checks which components are truly orphaned.
func (s *ApplicationServiceBase) filterOrphanedComponents(ctx context.Context, componentCandidates map[uuid.UUID]bool, serviceIDs map[uuid.UUID]bool) []uuid.UUID {
	var orphanedComponents []uuid.UUID

	for componentID := range componentCandidates {
		if s.isComponentOrphaned(ctx, componentID, serviceIDs) {
			orphanedComponents = append(orphanedComponents, componentID)
		}
	}

	return orphanedComponents
}

// isComponentOrphaned checks if a component has no remaining dependent services. A model component
// (catalog category "models") is never orphaned: it is a resource of its own, deleted only through
// the models API, never as part of an application deletion.
func (s *ApplicationServiceBase) isComponentOrphaned(ctx context.Context, componentID uuid.UUID, serviceIDs map[uuid.UUID]bool) bool {
	comp, err := s.ComponentRepo.GetByID(ctx, componentID)
	if err != nil || comp == nil {
		logger.ErrorfCtx(ctx, "failed to get component %s to check orphan status: %v", componentID, err)

		return false
	}

	if s.Provider.IsModelComponentType(comp.Type) {
		return false
	}

	dependentServices, err := s.ServiceDependencyRepo.GetServicesByDependency(ctx, componentID, models.DependencyTypeComponent)
	if err != nil {
		logger.ErrorfCtx(ctx, "failed to check component %s orphan status: %s", componentID, err)

		return false
	}

	for _, svcID := range dependentServices {
		if !serviceIDs[svcID] {
			return false
		}
	}

	return true
}

// Made with Bob
