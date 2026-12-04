package datasourceservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	apimodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	appservice "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository/application_service"
	catalogclient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	dbmodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	catalogtypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/project-ai-services/ai-services/internal/pkg/httpproxy"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	pkgutils "github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/stream"
)

const (
	// ErrMsgDatasourceNameExists is returned when a connector with the given name already exists.
	ErrMsgDatasourceNameExists = "Datasource with name %q already exists"
)

// ValidationError re-exported so callers use the same type as for application errors.
type ValidationError = validators.ValidationError

// DatasourceService is the single implementation of the datasource connector business logic.
// It is provider-agnostic: provider-specific behaviour (connection testing and
// sensitive-field identification) is delegated to a ConnectionTester looked up
// from the testers registry.
// Sensitive-field identification is derived at runtime from each provider's
// schema.json, keyed on format: "password".
type DatasourceService struct {
	connectorRepo   dbrepo.ConnectorRepository
	appRepo         dbrepo.ApplicationRepository
	svcDepRepo      dbrepo.ServiceDependencyRepository
	validator       *validators.ConnectorValidator
	catalogProvider *catalog.CatalogProvider
	workerRegistry  stream.WorkerRegistry
	encryptionKey   string
	// tokens supplies the catalog's own token for calls to a service's /v1/connectors.
	tokens catalogclient.InternalTokenProvider
	// testers maps providerID → ConnectionTester. Populated by NewDatasourceService.
	testers map[string]ConnectionTester
	// dataProviders maps providerID → DatasourceDataProvider. Populated by NewDatasourceService.
	dataProviders map[string]DatasourceDataProvider
}

// DefaultTesters returns the ConnectionTester for every known datasource provider, keyed by
// provider ID. It is the single registry of providers: add a new provider here and it is wired
// into both the DatasourceService and the connector sync job.
func DefaultTesters() map[string]ConnectionTester {
	return map[string]ConnectionTester{
		catalogconstants.DatasourceProviderObjectStorage: NewObjectStorageTester(),
		catalogconstants.DatasourceProviderFileSystem:    NewFileSystemTester(),
		catalogconstants.DatasourceProviderDb2ForI:       NewDb2ForITester(),
	}
}

// DefaultDataProviders returns the DatasourceDataProvider for every known datasource provider
// supporting data queries, keyed by provider ID.
func DefaultDataProviders() map[string]DatasourceDataProvider {
	return map[string]DatasourceDataProvider{
		catalogconstants.DatasourceProviderDb2ForI: NewDb2ForIDataProvider(),
	}
}

// NewDatasourceService creates a DatasourceService wired with all known provider testers.
// encryptionKey is the AES-256 key used to encrypt sensitive credential fields; it is
// injected by the caller (read from DB_ENCRYPTION_KEY at startup) rather than fetched
// from the environment at call time.
func NewDatasourceService(
	connectorRepo dbrepo.ConnectorRepository,
	appRepo dbrepo.ApplicationRepository,
	svcDepRepo dbrepo.ServiceDependencyRepository,
	validator *validators.ConnectorValidator,
	catalogProvider *catalog.CatalogProvider,
	workerRegistry stream.WorkerRegistry,
	encryptionKey string,
	tokens catalogclient.InternalTokenProvider,
) *DatasourceService {
	return &DatasourceService{
		connectorRepo:   connectorRepo,
		appRepo:         appRepo,
		svcDepRepo:      svcDepRepo,
		validator:       validator,
		catalogProvider: catalogProvider,
		workerRegistry:  workerRegistry,
		encryptionKey:   encryptionKey,
		tokens:          tokens,
		testers:         DefaultTesters(),
		dataProviders:   DefaultDataProviders(),
	}
}

// httpProxierFor returns an HTTPProxier for the given worker UUID by looking up
// the worker name from the registry. Returns an error if the worker is not connected.
func (s *DatasourceService) httpProxierFor(workerID *uuid.UUID) (httpproxy.HTTPProxier, error) {
	if workerID == nil {
		return nil, fmt.Errorf("application has no worker assigned")
	}

	workerName, ok := s.workerRegistry.WorkerNameByID(*workerID)
	if !ok {
		return nil, fmt.Errorf("worker %s is not connected", *workerID)
	}

	return httpproxy.NewRemoteHTTPProxier(workerName, s.workerRegistry), nil
}

// CreateDatasource is the single create flow shared by all providers:
//
//  1. Validate the request body (provider existence + JSON-schema param validation).
//  2. Duplicate-name guard (case-insensitive — handled by LOWER() in the DB query).
//  3. Test the connection — the outcome sets the initial connector status.
//  4. Encrypt sensitive credential fields derived from the provider's schema.json.
//  5. Persist the connector record.
func (s *DatasourceService) CreateDatasource(ctx context.Context, req apimodels.CreateDatasourceRequest) (*apimodels.CreateDatasourceResponse, error) {
	// Phase 1: validate request (provider existence + param schema).
	if err := s.validator.ValidateCreateDatasourceRequest(ctx, req); err != nil {
		return nil, err
	}

	// Phase 2: duplicate-name guard (case-insensitive — handled by LOWER() in the DB query).
	existing, err := s.connectorRepo.GetByName(ctx, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to check for existing connector: %w", err)
	}
	if existing != nil {
		return nil, &ValidationError{
			Code:    http.StatusConflict,
			Message: fmt.Sprintf(ErrMsgDatasourceNameExists, req.Name),
		}
	}

	// Phase 3: test connection — determines the initial connector status.
	tester, ok := s.testers[req.ProviderID]
	if !ok {
		// Should not happen after Phase 1 validation, but guard defensively.
		return nil, &ValidationError{
			Code:    http.StatusBadRequest,
			Message: fmt.Sprintf("No connection tester registered for provider %q", req.ProviderID),
		}
	}

	testErr := tester.TestConnection(ctx, req.Params)
	if testErr != nil {
		return nil, &ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("Connection test failed: %v", testErr),
		}
	}

	// Phase 4: derive sensitive fields from the provider's schema.json and encrypt.
	sensitiveFields, err := SensitiveFieldsForProvider(ctx, s.catalogProvider, req.ProviderID)
	if err != nil {
		return nil, err
	}

	encryptedParams, err := catalogutils.EncryptSensitiveFields(req.Params, sensitiveFields, s.encryptionKey)
	if err != nil {
		return nil, fmt.Errorf("failed to encrypt connector credentials: %w", err)
	}

	// Phase 5: persist the connector record.
	connector := &dbmodels.Connector{
		Name:      req.Name,
		Type:      catalogconstants.ConnectorTypeDatasource,
		Provider:  req.ProviderID,
		Status:    dbmodels.ConnectorStatusConnected,
		Metadata:  encryptedParams,
		CreatedBy: req.CreatedBy,
	}

	if err := s.connectorRepo.Insert(ctx, connector); err != nil {
		return nil, fmt.Errorf("failed to persist connector: %w", err)
	}

	return &apimodels.CreateDatasourceResponse{ID: connector.ID.String()}, nil
}

// GetDatasource retrieves a single datasource connector by UUID, returns its non-sensitive
// metadata, and enriches it with a list of connected services sourced from service_dependencies,
// each augmented with live sync state from the service's pod.
//
// Flow:
//  1. Fetch the connector (without credentials) — return 404 if absent.
//  2. Resolve the sensitive fields for this provider so they can be stripped from metadata.
//  3. Query service_dependencies for all services linked to this connector.
//  4. For each linked service, call GET /v1/connectors/{id} on its service pod to obtain
//     sync_status and service_details. Failures degrade gracefully to sync_status="unknown".
func (s *DatasourceService) GetDatasource(ctx context.Context, id uuid.UUID) (*apimodels.GetDatasourceResponse, error) {
	// Step 1: fetch connector including metadata so non-sensitive fields can be returned.
	// Sensitive fields are identified from the provider schema and stripped before the response
	// is built; they are never forwarded to the caller.
	connector, err := s.connectorRepo.GetByID(ctx, id, true)
	if err != nil {
		if errors.Is(err, dbrepo.ErrConnectorNotFound) {
			return nil, &ValidationError{
				Code:    http.StatusNotFound,
				Message: "datasource not found",
			}
		}

		return nil, fmt.Errorf("failed to fetch datasource: %w", err)
	}

	// Step 2: resolve provider display name and load schema to derive sensitive fields for stripping.
	providerName := connector.Provider
	if catalogConn, loadErr := s.catalogProvider.LoadConnector(catalogconstants.ConnectorTypeDatasource, connector.Provider); loadErr == nil {
		providerName = catalogConn.Name
	}

	sensitiveFields, err := SensitiveFieldsForProvider(ctx, s.catalogProvider, connector.Provider)
	if err != nil {
		return nil, err
	}

	// Steps 3–4: fetch linked applications and enrich each with live Digitize sync state.
	applications, err := s.buildConnectedApplications(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to build connected applications for datasource %s: %w", id, err)
	}

	return &apimodels.GetDatasourceResponse{
		ID:   connector.ID.String(),
		Name: connector.Name,
		Type: connector.Type,
		Provider: apimodels.DatasourceProviderInfo{
			ID:   connector.Provider,
			Name: providerName,
		},
		Status:       string(connector.Status),
		Message:      connector.Message,
		Metadata:     catalogutils.StripSensitiveFields(connector.Metadata, sensitiveFields),
		Applications: applications,
		CreatedAt:    connector.CreatedAt,
		UpdatedAt:    connector.UpdatedAt,
	}, nil
}

// GetDatasourceApplications returns the list of applications connected to the given datasource,
// enriched with live sync state from each downstream service pod.
//
// Flow:
//  1. Verify the datasource exists — returns 404 when it does not.
//  2. Delegate entirely to buildConnectedApplications, which issues the single DB join query
//     and fetches live sync state per application.
func (s *DatasourceService) GetDatasourceApplications(ctx context.Context, id uuid.UUID) (*apimodels.DatasourceApplicationsResponse, error) {
	// Step 1: existence check — fetch without credentials (no metadata needed here).
	if _, err := s.connectorRepo.GetByID(ctx, id, false); err != nil {
		if errors.Is(err, dbrepo.ErrConnectorNotFound) {
			return nil, &ValidationError{
				Code:    http.StatusNotFound,
				Message: "datasource not found",
			}
		}

		return nil, fmt.Errorf("failed to fetch datasource: %w", err)
	}

	// Step 2: build the enriched applications list, reusing the shared helper.
	applications, err := s.buildConnectedApplications(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to build connected applications for datasource %s: %w", id, err)
	}

	return &apimodels.DatasourceApplicationsResponse{
		DatasourceID: id.String(),
		Applications: applications,
	}, nil
}

// DeleteDatasource removes a datasource connector by ID.
// Returns 404 if not found, 409 if the connector is still linked to one or more services.
//
// The existence check, in-use check, and DELETE all run inside a single serializable
// transaction (owned by the repository layer) so a concurrent link cannot slip between
// the guard and the delete.
func (s *DatasourceService) DeleteDatasource(ctx context.Context, id uuid.UUID) error {
	linkedCount, err := s.connectorRepo.DeleteIfUnlinked(ctx, id, dbmodels.DependencyTypeConnector)
	if err != nil {
		if errors.Is(err, dbrepo.ErrConnectorNotFound) {
			return &ValidationError{
				Code:    http.StatusNotFound,
				Message: fmt.Sprintf("datasource %q not found", id),
			}
		}

		if errors.Is(err, dbrepo.ErrConnectorInUse) {
			return &ValidationError{
				Code:    http.StatusConflict,
				Message: fmt.Sprintf("datasource is connected to %d application(s) and cannot be deleted", linkedCount),
			}
		}

		return fmt.Errorf("failed to delete datasource: %w", err)
	}

	return nil
}

func (s *DatasourceService) resolveServiceProviders(serviceType, provider string) ([]string, bool, error) {
	if serviceType == "" {
		if provider != "" {
			return []string{provider}, false, nil
		}

		return nil, false, nil
	}

	if s.catalogProvider == nil {
		return nil, false, &ValidationError{
			Code:    http.StatusInternalServerError,
			Message: "catalog provider not configured",
		}
	}

	svc, err := s.catalogProvider.LoadService(serviceType)
	if err != nil {
		return nil, false, validators.BadRequest("invalid service_type %q; service not found", serviceType)
	}

	if svc.Datasource == nil {
		return nil, true, nil
	}

	supported := svc.Datasource.SupportedProviders
	if len(supported) == 0 {
		if provider != "" {
			return []string{provider}, false, nil
		}

		return nil, false, nil
	}

	if provider != "" {
		if !slices.Contains(supported, provider) {
			return nil, true, nil
		}

		return []string{provider}, false, nil
	}

	return supported, false, nil
}

func emptyDatasourceList(page, pageSize int) *apimodels.DatasourceListResponse {
	return &apimodels.DatasourceListResponse{
		Data: []apimodels.DatasourceResponse{},
		Pagination: catalogtypes.PaginationMetadata{
			Page:     page,
			PageSize: pageSize,
			HasPrev:  page > 1,
		},
	}
}

// ListDatasources returns a paginated list of datasource connectors, optionally filtered
// by status, provider, and service compatibility. Pagination mirrors the application and bundle list patterns:
// uses repository.ConnectorFilters with Limit/Offset derived from Page/PageSize.
func (s *DatasourceService) ListDatasources(ctx context.Context, req apimodels.ListDatasourcesRequest) (*apimodels.DatasourceListResponse, error) {
	providers, emptyResult, err := s.resolveServiceProviders(req.ServiceType, req.Provider)
	if err != nil {
		return nil, err
	}
	if emptyResult {
		return emptyDatasourceList(req.Page, req.PageSize), nil
	}

	filters := &dbrepo.ConnectorFilters{
		Type:      catalogconstants.ConnectorTypeDatasource,
		Status:    dbmodels.ConnectorStatus(req.Status),
		Providers: providers,
		Search:    req.Search,
		Limit:     req.PageSize,
		Offset:    (req.Page - 1) * req.PageSize,
	}

	totalCount, err := s.connectorRepo.GetCount(ctx, filters)
	if err != nil {
		return nil, fmt.Errorf("failed to count datasources: %w", err)
	}

	connectors, err := s.connectorRepo.List(ctx, filters)
	if err != nil {
		return nil, fmt.Errorf("failed to list datasources: %w", err)
	}

	// Collect connector IDs so connected-service counts can be fetched in one query.
	connectorIDs := make([]uuid.UUID, len(connectors))
	for i := range connectors {
		connectorIDs[i] = connectors[i].ID
	}

	serviceCounts, err := s.svcDepRepo.GetServiceCountByDependency(ctx, connectorIDs, dbmodels.DependencyTypeConnector)
	if err != nil {
		return nil, fmt.Errorf("failed to count connected services: %w", err)
	}

	data := make([]apimodels.DatasourceResponse, 0, len(connectors))
	for i := range connectors {
		data = append(data, *s.connectorToResponse(&connectors[i], serviceCounts[connectors[i].ID]))
	}

	totalPages := 0
	if totalCount > 0 {
		totalPages = (totalCount + req.PageSize - 1) / req.PageSize
	}

	return &apimodels.DatasourceListResponse{
		Data: data,
		Pagination: catalogtypes.PaginationMetadata{
			Page:       req.Page,
			PageSize:   req.PageSize,
			TotalItems: totalCount,
			TotalPages: totalPages,
			HasNext:    req.Page < totalPages,
			HasPrev:    req.Page > 1,
		},
	}, nil
}

// connectorToResponse converts a DB Connector model to a DatasourceResponse API model.
// The provider name is resolved from the catalog; if unavailable (e.g. provider removed from
// catalog), the name falls back to the stored provider ID so the response is never incomplete.
// connectedServices is passed in directly from the List query's COUNT projection; callers
// that do not have this value (GetByID) pass 0.
func (s *DatasourceService) connectorToResponse(c *dbmodels.Connector, connectedServices int) *apimodels.DatasourceResponse {
	providerName := c.Provider
	if catalogConnector, err := s.catalogProvider.LoadConnector(catalogconstants.ConnectorTypeDatasource, c.Provider); err == nil {
		providerName = catalogConnector.Name
	}

	return &apimodels.DatasourceResponse{
		ID:   c.ID.String(),
		Name: c.Name,
		Type: c.Type,
		Provider: apimodels.DatasourceProviderInfo{
			ID:   c.Provider,
			Name: providerName,
		},
		Status:            string(c.Status),
		Message:           c.Message,
		ConnectedServices: connectedServices,
		CreatedAt:         c.CreatedAt.Format(catalogconstants.RFC3339WithTimezone),
		UpdatedAt:         c.UpdatedAt.Format(catalogconstants.RFC3339WithTimezone),
	}
}

// buildConnectedServices queries service_dependencies for all services linked to the given
// connector and enriches each with live sync state from its service pod.
// GetLinkedServiceEndpoints issues a single JOIN query (service_dependencies → services →
// applications) returning the raw DB columns. The "api"-typed endpoint URL is extracted
// here from EndpointsJSON. A DB query failure is propagated to the caller.
// Sync-state fetch failures per service are non-fatal: ErrMsg is set on the item so the
// caller receives full context without the connector record being blocked.
func (s *DatasourceService) buildConnectedApplications(ctx context.Context, connectorID uuid.UUID) ([]apimodels.ConnectedApplicationItem, error) {
	linkedRows, err := s.svcDepRepo.GetLinkedServiceEndpoints(
		ctx,
		connectorID,
		dbmodels.DependencyTypeConnector,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query linked applications: %w", err)
	}

	applications := make([]apimodels.ConnectedApplicationItem, 0, len(linkedRows))
	for _, row := range linkedRows {
		baseURL := extractInternalEndpointURL(row.EndpointsJSON)

		app, appErr := s.appRepo.GetByID(ctx, row.ApplicationID)
		if appErr != nil {
			return nil, fmt.Errorf("failed to load application %s: %w", row.ApplicationID, appErr)
		}

		proxy, proxyErr := s.httpProxierFor(app.WorkerID)
		if proxyErr != nil {
			logger.WarningfCtx(ctx, "worker not reachable for application %s: %v", row.ApplicationID, proxyErr)

			continue
		}

		syncDetails := s.fetchServiceSyncDetails(ctx, proxy, connectorID, baseURL)

		// Resolve the type name from catalog metadata; fall back to catalog_id.
		typeName := row.ApplicationCatalogID
		if row.ApplicationDeploymentType == string(dbmodels.DeploymentTypeArchitectures) {
			if arch, err := s.catalogProvider.LoadArchitecture(row.ApplicationCatalogID); err == nil {
				typeName = arch.Name
			}
		} else {
			if svc, err := s.catalogProvider.LoadService(row.ApplicationCatalogID); err == nil {
				typeName = svc.Name
			}
		}

		item := apimodels.ConnectedApplicationItem{
			ID:             row.ApplicationID.String(),
			Name:           row.ApplicationName,
			CatalogID:      row.ApplicationCatalogID,
			Type:           typeName,
			SyncStatus:     syncDetails.SyncStatus,
			ServiceDetails: syncDetails.ServiceDetails,
			ErrMsg:         syncDetails.ErrMsg,
		}
		applications = append(applications, item)
	}

	return applications, nil
}

// ConnectDatasourcesToApplication links one or more datasource connectors to every eligible
// service (AcceptsDatasource == true) in the given application.
//
// Each datasource is processed independently — a failure for one does not abort the others.
// Results are returned per datasource. At least one eligible service must exist; the call
// returns 422 if none are found.
//
// Pass catalogtypes.EnforceAllowConnect for the HTTP connect endpoint or
// catalogtypes.SkipAllowConnect for the application-creation deploy path.
//
// serviceParams holds the deploy-time params keyed by service catalog ID. They are forwarded
// downstream as service_settings only for services with datasource.include_service_settings set.
// It may be nil (e.g. post-creation connect, where params are not available).
func (s *DatasourceService) ConnectDatasourcesToApplication(ctx context.Context, applicationID uuid.UUID, userID string, datasourceIDs []uuid.UUID, policy catalogtypes.ConnectPolicy, serviceParams apimodels.ServiceParams) (*apimodels.ConnectDatasourcesResponse, error) {
	// Verify application exists and ownership.
	app, err := appservice.LoadAppWithOwnership(ctx, s.appRepo, applicationID, userID)
	if err != nil {
		return nil, err
	}

	// Resolve eligible services once — shared across all datasources.
	linkedServices := s.eligibleServicesForApp(ctx, app)

	if len(linkedServices) == 0 {
		return nil, &ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: "no eligible running service with an API endpoint found in application",
		}
	}

	// Guard: for the connect API, reject if any eligible service does not permit post-creation connect.
	if policy == catalogtypes.EnforceAllowConnect {
		if err := s.checkAllowConnect(linkedServices); err != nil {
			return nil, err
		}
	}

	// Resolve the service_settings to forward once, shared across all datasources.
	serviceSettings := s.serviceSettingsByCatalogID(ctx, linkedServices, serviceParams)

	var connErrors []apimodels.DatasourceConnectionError

	for _, datasourceID := range datasourceIDs {
		_, connectErr := s.connectOneDatasource(ctx, datasourceID, linkedServices, serviceSettings)
		if connectErr != nil {
			connErrors = append(connErrors, apimodels.DatasourceConnectionError{
				DatasourceID: datasourceID.String(),
				Error:        connectErr.Error(),
			})
		}
	}

	if len(connErrors) == 0 {
		return nil, nil
	}

	return &apimodels.ConnectDatasourcesResponse{Errors: connErrors}, nil
}

// connectOneDatasource loads, decrypts, and propagates a single datasource connector
// to all eligible services. Returns the last connected service ID on success.
func (s *DatasourceService) connectOneDatasource(ctx context.Context, datasourceID uuid.UUID, linkedServices []dbrepo.LinkedServiceRow, serviceSettings apimodels.ServiceParams) (uuid.UUID, error) {
	connector, err := s.loadConnector(ctx, datasourceID)
	if err != nil {
		return uuid.Nil, err
	}

	// Verify catalog-level constraints for every target service.
	if err := s.validateServiceConstraints(ctx, linkedServices, connector.Provider); err != nil {
		return uuid.Nil, err
	}

	connectionDetails, err := s.decryptedConnectionDetails(ctx, connector)
	if err != nil {
		return uuid.Nil, err
	}

	// All eligible services belong to the same application — resolve runtime once.
	if len(linkedServices) == 0 {
		return uuid.Nil, nil
	}

	app, appErr := s.appRepo.GetByID(ctx, linkedServices[0].ApplicationID)
	if appErr != nil {
		return uuid.Nil, fmt.Errorf("failed to load application: %w", appErr)
	}

	proxy, proxyErr := s.httpProxierFor(app.WorkerID)
	if proxyErr != nil {
		return uuid.Nil, &ValidationError{
			Code:    http.StatusBadGateway,
			Message: fmt.Sprintf("worker not reachable: %v", proxyErr),
		}
	}

	var connectedServiceID uuid.UUID

	for _, svc := range linkedServices {
		if err := s.sendToService(ctx, proxy, svc, connector, connectionDetails, datasourceID, serviceSettings[svc.ServiceCatalogID]); err != nil {
			return uuid.Nil, err
		}

		connectedServiceID = svc.ServiceID
	}

	return connectedServiceID, nil
}

// eligibleServicesForApp returns the subset of services in applicationID whose catalog
// entry has AcceptsDatasource == true and which have a registered api-type endpoint.
func (s *DatasourceService) eligibleServicesForApp(ctx context.Context, app *dbmodels.Application) []dbrepo.LinkedServiceRow {
	var eligible []dbrepo.LinkedServiceRow

	for _, svc := range app.Services {
		catalogSvc, loadErr := s.catalogProvider.LoadService(svc.CatalogID)
		if loadErr != nil || !catalogSvc.AcceptsDatasource {
			continue
		}

		endpointsJSON, _ := json.Marshal(svc.Endpoints)
		url := extractInternalEndpointURL(endpointsJSON)
		if url == "" {
			logger.WarningfCtx(ctx, "service %s (%s) accepts datasource but has no internal endpoint — skipping", svc.ID, svc.CatalogID)

			continue
		}

		eligible = append(eligible, dbrepo.LinkedServiceRow{
			ServiceID:        svc.ID,
			ServiceCatalogID: svc.CatalogID,
			ApplicationID:    app.ID,
			ApplicationName:  app.Name,
			URL:              url,
		})
	}

	return eligible
}

// countDatasourcesForService returns the number of datasource connectors currently linked to the
// given service. Connector dependencies of other types (e.g. remote model connectors) are
// excluded, matching the creation-time check. It is used to enforce datasource.max_connections
// at connect time.
func (s *DatasourceService) countDatasourcesForService(ctx context.Context, serviceID uuid.UUID) (int, error) {
	deps, err := s.svcDepRepo.GetDependenciesByServiceID(ctx, serviceID)
	if err != nil {
		return 0, fmt.Errorf("failed to count datasources for service %s: %w", serviceID, err)
	}

	var connectorIDs []uuid.UUID

	for _, dep := range deps {
		if dep.DependencyType == dbmodels.DependencyTypeConnector {
			connectorIDs = append(connectorIDs, dep.DependencyID)
		}
	}

	if len(connectorIDs) == 0 {
		return 0, nil
	}

	connectors, err := s.connectorRepo.GetByIDs(ctx, connectorIDs)
	if err != nil {
		return 0, fmt.Errorf("failed to load connectors for service %s: %w", serviceID, err)
	}

	return validators.CountDatasourceConnectors(maps.Values(connectors), func(c dbmodels.Connector) string {
		return c.Type
	}), nil
}

// validateServiceConstraints checks provider-compatibility and max-connections constraints for each
// linked service before a datasource is connected. It is extracted to keep connectOneDatasource flat.
func (s *DatasourceService) validateServiceConstraints(ctx context.Context, linkedServices []dbrepo.LinkedServiceRow, provider string) error {
	for _, svc := range linkedServices {
		catalogSvc, loadErr := s.catalogProvider.LoadService(svc.ServiceCatalogID)
		if loadErr != nil {
			return fmt.Errorf("failed to load catalog service %q: %w", svc.ServiceCatalogID, loadErr)
		}

		if err := validators.ValidateDatasourceProviderSupported(catalogSvc, provider, svc.ServiceCatalogID); err != nil {
			return err
		}

		existingCount, countErr := s.countDatasourcesForService(ctx, svc.ServiceID)
		if countErr != nil {
			return countErr
		}

		if err := validators.ValidateMaxConnectionsOnConnect(catalogSvc, svc.ServiceCatalogID, existingCount); err != nil {
			return err
		}
	}

	return nil
}

// loadConnector fetches the connector by ID (with credentials). Returns a typed ValidationError on 404.
func (s *DatasourceService) loadConnector(ctx context.Context, datasourceID uuid.UUID) (*dbmodels.Connector, error) {
	connector, err := s.connectorRepo.GetByID(ctx, datasourceID, true)
	if err != nil {
		if errors.Is(err, dbrepo.ErrConnectorNotFound) {
			return nil, &ValidationError{
				Code:    http.StatusNotFound,
				Message: fmt.Sprintf("datasource %s not found", datasourceID),
			}
		}

		return nil, fmt.Errorf("failed to load connector: %w", err)
	}

	return connector, nil
}

// decryptedConnectionDetails loads the provider schema and returns the connector metadata
// with all sensitive (format:"password") fields decrypted in-memory.
func (s *DatasourceService) decryptedConnectionDetails(ctx context.Context, connector *dbmodels.Connector) (map[string]any, error) {
	sensitiveFields, err := SensitiveFieldsForProvider(ctx, s.catalogProvider, connector.Provider)
	if err != nil {
		return nil, err
	}

	return catalogutils.DecryptSensitiveFields(connector.Metadata, sensitiveFields, s.encryptionKey)
}

// providerSchema loads and decodes the schema.json of the given datasource provider.
func providerSchema(ctx context.Context, catalogProvider *catalog.CatalogProvider, providerID string) (map[string]any, error) {
	rawSchema, err := catalogProvider.GetConnectorProviderParams(ctx, catalogconstants.ConnectorTypeDatasource, providerID)
	if err != nil {
		return nil, fmt.Errorf("failed to load schema for provider %q: %w", providerID, err)
	}

	schema, err := pkgutils.ConvertRawJsontoMap(rawSchema)
	if err != nil {
		return nil, fmt.Errorf("failed to decode schema for provider %q: %w", providerID, err)
	}

	return schema, nil
}

// SensitiveFieldsForProvider loads the provider schema and derives the set of
// sensitive (format: "password") field keys. Used by Create, Get, Decrypt and the connector sync job.
func SensitiveFieldsForProvider(ctx context.Context, catalogProvider *catalog.CatalogProvider, providerID string) (map[string]bool, error) {
	schema, err := providerSchema(ctx, catalogProvider, providerID)
	if err != nil {
		return nil, err
	}

	return catalogutils.SensitiveFieldsFromSchema(schema), nil
}

// sendToService POSTs the connector payload to a single eligible service and records the
// service_dependency row. Returns a *ValidationError on downstream failure.
func (s *DatasourceService) sendToService(
	ctx context.Context,
	proxy httpproxy.HTTPProxier,
	svc dbrepo.LinkedServiceRow,
	connector *dbmodels.Connector,
	connectionDetails map[string]any,
	datasourceID uuid.UUID,
	serviceSettings map[string]any,
) error {
	if svc.URL == "" {
		return fmt.Errorf("service %s (%s) accepts datasource but has no API endpoint — skipping", svc.ServiceID, svc.ServiceCatalogID)
	}

	// Extract allowed_extensions from connection_details — stored there during CreateDatasource.
	var allowedExtensions []string
	if raw, ok := connectionDetails["allowed_extensions"]; ok {
		if exts, ok := raw.([]any); ok {
			for _, e := range exts {
				if s, ok := e.(string); ok {
					allowedExtensions = append(allowedExtensions, s)
				}
			}
		}
	}

	connectReq := apimodels.ConnectDatasourceRequest{
		ID:                connector.ID.String(),
		Name:              connector.Name,
		Type:              connector.Provider,
		AllowedExtensions: allowedExtensions,
		ConnectionDetails: connectionDetails,
		ServiceSettings:   serviceSettings,
	}

	if err := catalogclient.NewServiceClient(proxy, svc.URL, s.tokens).Connect(ctx, connectReq); err != nil {
		return &ValidationError{
			Code:    http.StatusBadGateway,
			Message: fmt.Sprintf("failed to connect datasource to service %s: %v", svc.ServiceCatalogID, err),
		}
	}

	// Record the connector dependency so it survives restarts.
	dep := &dbmodels.ServiceDependency{
		ServiceID:      svc.ServiceID,
		DependencyID:   datasourceID,
		DependencyType: dbmodels.DependencyTypeConnector,
	}

	if depErr := s.svcDepRepo.AddDependency(ctx, dep); depErr != nil {
		logger.ErrorfCtx(ctx, "failed to record connector dependency for service %s: %v", svc.ServiceID, depErr)
	}

	return nil
}

// serviceSettingsByCatalogID returns the subset of serviceParams, keyed by service catalog ID,
// to forward as service_settings: only for the linked services whose catalog entry sets
// datasource.include_service_settings and that have params. A catalog lookup failure is logged
// and that service is skipped, so its settings are not forwarded.
func (s *DatasourceService) serviceSettingsByCatalogID(ctx context.Context, linkedServices []dbrepo.LinkedServiceRow, serviceParams apimodels.ServiceParams) apimodels.ServiceParams {
	settings := make(apimodels.ServiceParams)

	for _, svc := range linkedServices {
		params := serviceParams[svc.ServiceCatalogID]
		if len(params) == 0 {
			continue
		}

		catalogSvc, err := s.catalogProvider.LoadService(svc.ServiceCatalogID)
		if err != nil {
			logger.ErrorfCtx(ctx, "failed to load catalog service %s; service_settings will not be forwarded: %v", svc.ServiceCatalogID, err)

			continue
		}

		if catalogSvc.Datasource != nil && catalogSvc.Datasource.IncludeServiceSettings {
			settings[svc.ServiceCatalogID] = params
		}
	}

	return settings
}

// UpdateDatasource updates only the updatable credential fields for a datasource.
// Updatable fields are those whose ui:section is "Authentication" in the provider's schema.json.
// Sensitive fields (format: "password") are derived from the same schema, consistent with Create.
//
// The update flow:
//  1. Fetch the existing connector (with encrypted credentials).
//  2. Load the provider schema to derive updatable and sensitive fields.
//  3. Filter the request to only the updatable fields for this provider.
//  4. Decrypt the existing metadata to obtain the full current field set.
//  5. Merge: start from the existing decrypted metadata, then overlay the filtered updates.
//  6. Run the connectivity test against the merged (full) metadata.
//  7. If the test fails, return 422 — the record is left unchanged.
//  8. Encrypt, persist, propagate, and return via persistAndPropagate.
func (s *DatasourceService) UpdateDatasource(ctx context.Context, id uuid.UUID, req apimodels.UpdateDatasourceRequest) (*apimodels.UpdateDatasourceResponse, error) {
	// Phase 1: fetch existing connector (metadata required for merging and decryption).
	existing, err := s.connectorRepo.GetByID(ctx, id, true)
	if err != nil {
		if errors.Is(err, dbrepo.ErrConnectorNotFound) {
			return nil, &ValidationError{Code: http.StatusNotFound, Message: "datasource not found"}
		}

		return nil, fmt.Errorf("failed to fetch existing connector: %w", err)
	}

	// Phase 2: load provider schema to derive updatable and sensitive fields.
	schema, err := providerSchema(ctx, s.catalogProvider, existing.Provider)
	if err != nil {
		return nil, err
	}

	updatable := catalogutils.UpdatableFieldsFromSchema(schema)
	sensitive := catalogutils.SensitiveFieldsFromSchema(schema)

	// Phase 3: look up the ConnectionTester for this provider.
	tester, ok := s.testers[existing.Provider]
	if !ok {
		// Should not happen in normal operation — means the stored provider ID has no registered
		// tester (server-side misconfiguration). Log it so it is diagnosable.
		logger.ErrorfCtx(ctx, "no connection tester registered for provider %q on connector %s", existing.Provider, id)

		return nil, fmt.Errorf("no connection tester registered for provider %q", existing.Provider)
	}

	// Phase 4: filter the request to only the updatable fields for this provider.
	// Return 400 if the caller supplied only structural (immutable) fields — there is nothing
	// to update and running a connectivity test would be misleading.
	filteredUpdates := filterUpdatableFields(req.Params, updatable)
	if len(filteredUpdates) == 0 {
		return nil, &ValidationError{
			Code:    http.StatusBadRequest,
			Message: fmt.Sprintf("request contains no updatable fields for provider %q; updatable fields are the Authentication parameters defined in the provider schema", existing.Provider),
		}
	}

	// Phase 5: decrypt existing metadata to get the full current field set.
	decryptedExisting, err := catalogutils.DecryptSensitiveFields(existing.Metadata, sensitive, s.encryptionKey)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt existing connector credentials: %w", err)
	}

	// Phase 6: merge — start from the existing full metadata, then overlay the filtered updates.
	merged := pkgutils.MergeMaps(decryptedExisting, filteredUpdates)

	// Phase 7: connectivity test with the merged metadata.
	if testErr := tester.TestConnection(ctx, merged); testErr != nil {
		return nil, &ValidationError{
			Code:    http.StatusUnprocessableEntity,
			Message: fmt.Sprintf("Connection test failed: %v", testErr),
		}
	}

	// Phase 8: encrypt, persist, propagate to Digitize, and build the response.
	return s.persistAndPropagate(ctx, id, merged, sensitive, updatable)
}

// GetApplicationDatasource returns the catalog identity and live sync state for
// a datasource linked to the given application.
//
// Flow:
//  1. Verify the application exists — returns 404 if not found.
//  2. Verify the datasource connector exists — returns 404 if not found.
//  3. Scan service_dependencies rows for this datasource; on the first row whose
//     applicationID matches, capture the endpoint URL and break. Returns 404 when
//     no matching row is found — meaning the datasource is not connected to this application.
//  4. Resolve provider display name via CatalogProvider.LoadConnector; falls back to the
//     stored provider ID so the response is never blocked by a missing catalog entry.
//  5. Fetch live sync state using the captured endpoint URL; degrades gracefully to
//     sync_status="unknown" when the service is unreachable.
func (s *DatasourceService) GetApplicationDatasource(ctx context.Context, applicationID, datasourceID uuid.UUID) (*apimodels.GetApplicationDatasourceResponse, error) {
	// Step 1: verify the application exists.
	app, err := s.appRepo.GetByID(ctx, applicationID)
	if err != nil {
		return nil, fmt.Errorf("failed to load application: %w", err)
	}

	if app == nil {
		return nil, &ValidationError{
			Code:    http.StatusNotFound,
			Message: fmt.Sprintf("application %s not found", applicationID),
		}
	}

	// Step 2: verify the datasource connector exists (credentials not needed for this response).
	connector, err := s.connectorRepo.GetByID(ctx, datasourceID, false)
	if err != nil {
		if errors.Is(err, dbrepo.ErrConnectorNotFound) {
			return nil, &ValidationError{
				Code:    http.StatusNotFound,
				Message: fmt.Sprintf("datasource %s not found", datasourceID),
			}
		}

		return nil, fmt.Errorf("failed to fetch datasource: %w", err)
	}

	// Step 3: confirm the datasource is linked to this application and capture its endpoint URL.
	baseURL, err := s.resolveLinkedEndpoint(ctx, applicationID, datasourceID)
	if err != nil {
		return nil, err
	}

	// Step 4: resolve provider display name; fall back to stored provider ID on catalog miss.
	providerName := connector.Provider
	if catalogConn, loadErr := s.catalogProvider.LoadConnector(catalogconstants.ConnectorTypeDatasource, connector.Provider); loadErr == nil {
		providerName = catalogConn.Name
	}

	// Step 5: fetch live sync state using the endpoint URL captured in step 3.
	// Degrades gracefully to sync_status="unknown" when the service is unreachable.
	proxy, proxyErr := s.httpProxierFor(app.WorkerID)
	if proxyErr != nil {
		logger.WarningfCtx(ctx, "worker not reachable for application %s: %v", applicationID, proxyErr)
	}

	syncDetails := s.fetchServiceSyncDetails(ctx, proxy, datasourceID, baseURL)

	return &apimodels.GetApplicationDatasourceResponse{
		ID:          connector.ID.String(),
		Name:        connector.Name,
		Status:      string(connector.Status),
		Message:     connector.Message,
		Provider:    apimodels.DatasourceProviderInfo{ID: connector.Provider, Name: providerName},
		SyncDetails: syncDetails,
	}, nil
}

// DisconnectDatasourcesFromApplication removes a single datasource connector from each
// service it is connected to within the given application, then removes the
// service_dependency rows.
//
// Flow:
//  1. Verify the application exists — return 404 if not.
//  2. Verify the datasource exists — return 404 if not.
//  3. Query service_dependencies for (datasourceID, applicationID) to confirm the datasource
//     is actually connected. Return 404 if no rows are found.
//  4. Guard: reject if any linked service does not permit disconnect (allow_disconnect == false).
//  5. For each confirmed row, call DELETE /v1/connectors/{id} on the Digitize endpoint,
//     then remove the service_dependency row.
func (s *DatasourceService) DisconnectDatasourcesFromApplication(ctx context.Context, applicationID uuid.UUID, userID string, datasourceID uuid.UUID) error {
	// Step 1: verify application exists and ownership.
	app, err := appservice.LoadAppWithOwnership(ctx, s.appRepo, applicationID, userID)
	if err != nil {
		return err
	}

	// Step 2: verify datasource exists.
	if _, err := s.loadConnector(ctx, datasourceID); err != nil {
		return err
	}

	// Step 3: confirm the datasource is connected to this application.
	linkedServices, err := s.svcDepRepo.GetLinkedServiceEndpoints(ctx, datasourceID, dbmodels.DependencyTypeConnector)
	if err != nil {
		return fmt.Errorf("failed to query connected services: %w", err)
	}

	var appLinked []dbrepo.LinkedServiceRow
	for _, svc := range linkedServices {
		if svc.ApplicationID == applicationID {
			appLinked = append(appLinked, svc)
		}
	}

	if len(appLinked) == 0 {
		return &ValidationError{
			Code:    http.StatusNotFound,
			Message: fmt.Sprintf("datasource %s is not connected to application %s", datasourceID, applicationID),
		}
	}

	// Step 4: guard — reject before any downstream call if any service blocks disconnect.
	if err := s.checkAllowDisconnect(appLinked); err != nil {
		return err
	}

	// Resolve proxier once from the already-loaded app.
	proxy, proxyErr := s.httpProxierFor(app.WorkerID)
	if proxyErr != nil {
		logger.WarningfCtx(ctx, "worker not reachable for application %s during disconnect: %v", applicationID, proxyErr)
	}

	return s.disconnectOneDatasource(ctx, proxy, datasourceID, appLinked)
}

// disconnectOneDatasource calls DELETE /v1/connectors/{id} on each linked service and
// removes the service_dependency row.
// A 404 from the downstream service is treated as success — the connector was already
// removed (idempotency for partial-failure retries). DB cleanup failures are logged
// but do not block the caller.
func (s *DatasourceService) disconnectOneDatasource(ctx context.Context, proxy httpproxy.HTTPProxier, datasourceID uuid.UUID, linkedServices []dbrepo.LinkedServiceRow) error {
	for _, svc := range linkedServices {
		url := extractInternalEndpointURL(svc.EndpointsJSON)
		if url != "" {
			err := catalogclient.NewServiceClient(proxy, url, s.tokens).Disconnect(ctx, datasourceID.String())
			if err != nil {
				var httpErr *catalogclient.ServiceHTTPError
				if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
					logger.InfofCtx(ctx, "connector %s not found on service %s, continuing cleanup", datasourceID, svc.ServiceCatalogID)
				} else {
					return &ValidationError{
						Code:    http.StatusBadGateway,
						Message: fmt.Sprintf("failed to disconnect datasource from service %s: %v", svc.ServiceCatalogID, err),
					}
				}
			}
		}

		if err := s.svcDepRepo.RemoveDependency(ctx, svc.ServiceID, datasourceID); err != nil {
			logger.ErrorfCtx(ctx, "failed to remove connector dependency for service %s: %v", svc.ServiceID, err)
		}
	}

	return nil
}

// checkAllowConnect returns an error if any service in the list fails to load from the catalog
// or has allow_connect == false in its catalog datasource settings.
func (s *DatasourceService) checkAllowConnect(services []dbrepo.LinkedServiceRow) error {
	for _, svc := range services {
		catalogSvc, loadErr := s.catalogProvider.LoadService(svc.ServiceCatalogID)
		if loadErr != nil {
			return fmt.Errorf("failed to load catalog service %q: %w", svc.ServiceCatalogID, loadErr)
		}

		if catalogSvc.Datasource != nil && !catalogSvc.Datasource.CanConnect() {
			return validators.Unprocessable("service %q does not allow post-creation datasource connect", svc.ServiceCatalogID)
		}
	}

	return nil
}

// checkAllowDisconnect returns an error if any service in the list fails to load from the catalog
// or has allow_disconnect == false in its catalog datasource settings.
func (s *DatasourceService) checkAllowDisconnect(services []dbrepo.LinkedServiceRow) error {
	for _, svc := range services {
		catalogSvc, loadErr := s.catalogProvider.LoadService(svc.ServiceCatalogID)
		if loadErr != nil {
			return fmt.Errorf("failed to load catalog service %q: %w", svc.ServiceCatalogID, loadErr)
		}

		if catalogSvc.Datasource != nil && !catalogSvc.Datasource.CanDisconnect() {
			return validators.Unprocessable("service %q does not allow datasource disconnect", svc.ServiceCatalogID)
		}
	}

	return nil
}

// resolveLinkedEndpoint confirms that datasourceID is linked to a service belonging to
// applicationID and returns the API endpoint URL for that service. A datasource can
// appear at most once per application, so the loop breaks on the first match.
func (s *DatasourceService) resolveLinkedEndpoint(ctx context.Context, applicationID, datasourceID uuid.UUID) (string, error) {
	allRows, err := s.svcDepRepo.GetLinkedServiceEndpoints(ctx, datasourceID, dbmodels.DependencyTypeConnector)
	if err != nil {
		return "", fmt.Errorf("failed to query linked services for datasource %s: %w", datasourceID, err)
	}

	for _, row := range allRows {
		if row.ApplicationID == applicationID {
			return extractInternalEndpointURL(row.EndpointsJSON), nil
		}
	}

	return "", &ValidationError{
		Code:    http.StatusNotFound,
		Message: "datasource not connected to this application",
	}
}

// persistAndPropagate encrypts merged metadata, writes it to the DB, propagates the
// new (plain-text) credentials to every linked Digitize service, and returns the
// response DTO. It is called only after a successful connectivity test.
func (s *DatasourceService) persistAndPropagate(
	ctx context.Context,
	id uuid.UUID,
	merged map[string]any,
	sensitiveFields map[string]bool,
	updatable map[string]bool,
) (*apimodels.UpdateDatasourceResponse, error) {
	encryptedMerged, err := catalogutils.EncryptSensitiveFields(merged, sensitiveFields, s.encryptionKey)
	if err != nil {
		return nil, fmt.Errorf("failed to encrypt connector credentials: %w", err)
	}

	updated, err := s.connectorRepo.Update(ctx, id, dbrepo.ConnectorUpdateFields{
		Metadata: encryptedMerged,
		Status:   dbmodels.ConnectorStatusConnected,
		Message:  "",
	})
	if err != nil {
		if errors.Is(err, dbrepo.ErrConnectorNotFound) {
			return nil, &ValidationError{Code: http.StatusNotFound, Message: "datasource not found"}
		}

		return nil, fmt.Errorf("failed to update connector: %w", err)
	}

	// Propagate plain-text credentials to linked Digitize services — never the encrypted form.
	propagationErrors := s.propagateCredentials(ctx, id, updatable, merged)

	resp := &apimodels.UpdateDatasourceResponse{
		DatasourceItem: datasourceItemFromConnector(updated),
	}

	if len(propagationErrors) > 0 {
		resp.PropagationErrors = propagationErrors
	}

	return resp, nil
}

// propagateCredentials calls PUT /v1/connectors/<datasourceID> on every Digitize service
// linked to this datasource. Each call is retried once on failure. Errors are collected and
// returned; a failure does not roll back the DB update.
// credFields is the set of fields to include in the propagation payload (the updatable fields).
func (s *DatasourceService) propagateCredentials(
	ctx context.Context,
	datasourceID uuid.UUID,
	credFields map[string]bool,
	fullMerged map[string]any,
) []apimodels.PropagationError {
	// GetLinkedServiceEndpoints issues a single JOIN query:
	//   service_dependencies → services → applications
	// returning the application identity and the service's runtime endpoint URL for
	// each row where dependency_id = datasourceID AND dependency_type = 'connector'.
	serviceEndpoints, err := s.svcDepRepo.GetLinkedServiceEndpoints(
		ctx,
		datasourceID,
		dbmodels.DependencyTypeConnector,
	)
	if err != nil {
		// Non-fatal: log the error and surface it as a propagation failure rather than
		// returning a 500 — the DB record was already updated successfully.
		logger.WarningfCtx(ctx, "failed to query linked service endpoints for datasource %s: %v", datasourceID, err)

		return []apimodels.PropagationError{{
			ID:    "",
			Name:  "unknown",
			Error: fmt.Sprintf("failed to query linked service endpoints: %v", err),
		}}
	}

	if len(serviceEndpoints) == 0 {
		return nil
	}

	// Build the credential payload — only the updatable (Authentication) fields for this provider.
	credPayload := filterUpdatableFields(fullMerged, credFields)

	var propErrors []apimodels.PropagationError

	for _, svc := range serviceEndpoints {
		if propErr := s.propagateToService(ctx, datasourceID, credPayload, svc); propErr != nil {
			propErrors = append(propErrors, *propErr)
		}
	}

	return propErrors
}

// propagateToService pushes updated credentials to a single linked service endpoint.
// Returns a PropagationError if the service is unreachable or the update fails, nil on success.
func (s *DatasourceService) propagateToService(
	ctx context.Context,
	datasourceID uuid.UUID,
	credPayload map[string]any,
	svc dbrepo.LinkedServiceRow,
) *apimodels.PropagationError {
	baseURL := extractInternalEndpointURL(svc.EndpointsJSON)
	if baseURL == "" {
		return &apimodels.PropagationError{
			ID:    svc.ApplicationID.String(),
			Name:  svc.ApplicationName,
			Error: "service has no reachable endpoint",
		}
	}

	app, appErr := s.appRepo.GetByID(ctx, svc.ApplicationID)
	if appErr != nil {
		return &apimodels.PropagationError{
			ID:    svc.ApplicationID.String(),
			Name:  svc.ApplicationName,
			Error: fmt.Sprintf("failed to load application: %v", appErr),
		}
	}

	proxy, proxyErr := s.httpProxierFor(app.WorkerID)
	if proxyErr != nil {
		return &apimodels.PropagationError{
			ID:    svc.ApplicationID.String(),
			Name:  svc.ApplicationName,
			Error: fmt.Sprintf("worker not reachable: %v", proxyErr),
		}
	}

	if err := catalogclient.NewServiceClient(proxy, baseURL, s.tokens).UpdateConnector(ctx, datasourceID.String(), credPayload); err != nil {
		return &apimodels.PropagationError{
			ID:    svc.ApplicationID.String(),
			Name:  svc.ApplicationName,
			Error: err.Error(),
		}
	}

	return nil
}

// filterUpdatableFields returns a new map containing only the keys present in allowed.
// Keys not in allowed are silently dropped.
func filterUpdatableFields(input map[string]any, allowed map[string]bool) map[string]any {
	result := make(map[string]any, len(allowed))
	for k, v := range input {
		if allowed[k] {
			result[k] = v
		}
	}

	return result
}

// datasourceItemFromConnector converts a Connector DB model to the public DatasourceItem DTO.
// This is the single place that maps model fields to response fields, avoiding drift when
// new columns are added to the Connector model.
func datasourceItemFromConnector(c *dbmodels.Connector) apimodels.DatasourceItem {
	return apimodels.DatasourceItem{
		ID:        c.ID,
		Name:      c.Name,
		Type:      c.Type,
		Provider:  c.Provider,
		Status:    string(c.Status),
		Message:   c.Message,
		CreatedBy: c.CreatedBy,
		CreatedAt: c.CreatedAt,
		UpdatedAt: c.UpdatedAt,
	}
}

// fetchServiceSyncDetails calls GET /v1/connectors/{connectorID} and returns a
// fully-populated ServiceSyncDetails. Degrades gracefully on failure.
func (s *DatasourceService) fetchServiceSyncDetails(ctx context.Context, proxy httpproxy.HTTPProxier, connectorID uuid.UUID, baseURL string) apimodels.ServiceSyncDetails {
	if baseURL == "" {
		return apimodels.ServiceSyncDetails{
			SyncStatus: "unknown",
			ErrMsg:     "no api endpoint registered for this service",
		}
	}

	state, err := catalogclient.NewServiceClient(proxy, baseURL, s.tokens).GetConnectorSync(ctx, connectorID.String())
	if err != nil {
		logger.WarningfCtx(ctx, "failed to fetch sync state for connector %s from %s: %v", connectorID, baseURL, err)

		return apimodels.ServiceSyncDetails{
			SyncStatus: "unknown",
			ErrMsg:     fmt.Sprintf("failed to fetch sync state: %v", err),
		}
	}

	return apimodels.ServiceSyncDetails{
		SyncStatus:     state.SyncStatus,
		Message:        state.Message,
		ServiceDetails: state.ServiceDetails,
	}
}

// extractInternalEndpointURL parses a JSONB endpoints array and returns the URL of the
// first entry whose "type" is "internal". The internal endpoint is the plain-HTTP pod-to-pod
// URL (http://podname:port) stored at deploy time.
// Returns an empty string when the array is empty, malformed, or contains no "internal" entry.
func extractInternalEndpointURL(endpointsJSON json.RawMessage) string {
	if len(endpointsJSON) == 0 {
		return ""
	}

	var endpoints []map[string]any
	if err := json.Unmarshal(endpointsJSON, &endpoints); err != nil {
		return ""
	}

	for _, ep := range endpoints {
		if t, ok := ep["type"].(string); ok && t == "internal" {
			if u, ok := ep["url"].(string); ok {
				return u
			}
		}
	}

	return ""
}

// ListApplicationDatasources returns a paginated list of datasource connectors linked to the
// given application, enriched with live sync state from the connected service pod.
//
// Pagination is driven entirely by the service response:
//  1. All connector IDs for the application are fetched from the DB in one query.
//  2. The service pod is called once with the requested limit/offset; its Total field
//     drives the pagination metadata returned to the caller.
//  3. The DB connectors for the IDs returned by the service are fetched in one bulk query.
//
// This eliminates both the DB-vs-service pagination mismatch (the old per-page DB offset
// could return a different slice than the service's own offset) and the N per-connector
// DB round-trips.
//
// Returns a *ValidationError with code 404 when the application does not exist.
func (s *DatasourceService) ListApplicationDatasources(ctx context.Context, req apimodels.ListApplicationDatasourcesRequest) (*apimodels.ApplicationDatasourceListResponse, error) {
	appID, err := uuid.Parse(req.ApplicationID)
	if err != nil {
		return nil, &ValidationError{Code: http.StatusBadRequest, Message: "invalid application ID"}
	}

	app, err := s.appRepo.GetByID(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("failed to look up application: %w", err)
	}

	if app == nil {
		return nil, &ValidationError{Code: http.StatusNotFound, Message: "application not found"}
	}

	// Fetch all datasource connector IDs for this app so we can locate the service base URL.
	// Remote model connectors are linked the same way and must not be picked as the datasource.
	allConnectorIDs, err := s.svcDepRepo.GetConnectorsByAppID(ctx, appID, catalogconstants.ConnectorTypeDatasource)
	if err != nil {
		return nil, fmt.Errorf("failed to list application connectors: %w", err)
	}

	proxy, err := s.httpProxierFor(app.WorkerID)
	if err != nil {
		return nil, &ValidationError{Code: http.StatusBadGateway, Message: fmt.Sprintf("worker not reachable: %v", err)}
	}

	offset := (req.Page - 1) * req.PageSize

	// Resolve the service base URL and call GET /v1/connectors with the caller's pagination
	// params. The service response is authoritative for both the page content and total count.
	baseURL, servicePage := s.fetchServiceConnectors(ctx, proxy, appID, allConnectorIDs, req.PageSize, offset, req.Search)

	// The service pod may still return a connector with status="delete pending" after
	// DisconnectDatasourcesFromApplication has removed its service_dependencies row but
	// before the pod finishes its async teardown. Drop any such stale entries so they
	// do not reappear in the list response. allConnectorIDs is the authoritative set of
	// connectors that are still linked to this application in the DB.
	dropped := filterServiceDeletionPendingDatasources(servicePage.ByID, allConnectorIDs)

	data, err := s.buildDatasourcePage(ctx, baseURL, servicePage.ByID, servicePage.Order)
	if err != nil {
		return nil, err
	}

	// Adjust the authoritative total downward by however many stale "delete pending"
	// entries were removed from this page, so pagination counts stay consistent.
	total := servicePage.Total - dropped
	if total < 0 {
		total = 0
	}
	totalPages := 0
	if total > 0 {
		totalPages = (total + req.PageSize - 1) / req.PageSize
	}

	return &apimodels.ApplicationDatasourceListResponse{
		Data: data,
		Pagination: catalogtypes.PaginationMetadata{
			Page:       req.Page,
			PageSize:   req.PageSize,
			TotalItems: total,
			TotalPages: totalPages,
			HasNext:    req.Page < totalPages,
			HasPrev:    req.Page > 1,
		},
	}, nil
}

// fetchServiceConnectors resolves the service base URL from the first connector ID in the
// list via GetLinkedServiceEndpoints, then calls GET /v1/connectors via HTTPProxy.
// Only rows belonging to appID are considered when selecting the base URL, preventing a
// mismatch when the same connector is linked to multiple applications.
// Returns an empty-page result when no endpoint is found or the call fails.
func (s *DatasourceService) fetchServiceConnectors(ctx context.Context, proxy httpproxy.HTTPProxier, appID uuid.UUID, connectorIDs []uuid.UUID, limit, offset int, search string) (string, catalogclient.ServiceConnectorPage) {
	empty := catalogclient.ServiceConnectorPage{ByID: make(map[string]apimodels.ConnectorItem)}

	if len(connectorIDs) == 0 {
		return "", empty
	}

	linkedRows, err := s.svcDepRepo.GetLinkedServiceEndpoints(ctx, connectorIDs[0], dbmodels.DependencyTypeConnector)
	if err != nil {
		logger.WarningfCtx(ctx, "failed to resolve service endpoint for connector %s: %v", connectorIDs[0], err)

		return "", empty
	}

	baseURL := ""
	for _, row := range linkedRows {
		if row.ApplicationID != appID {
			continue
		}

		if u := extractInternalEndpointURL(row.EndpointsJSON); u != "" {
			baseURL = u

			break
		}
	}

	if baseURL == "" {
		return "", empty
	}

	page, err := catalogclient.NewServiceClient(proxy, baseURL, s.tokens).ListConnectors(ctx, limit, offset, search)
	if err != nil {
		logger.WarningfCtx(ctx, "failed to list connectors from service at %s: %v", baseURL, err)

		return baseURL, empty
	}

	return baseURL, *page
}

// filterServiceDeletionPendingDatasources removes entries from serviceItems whose IDs are
// not present in ownedIDs. This handles the window between DisconnectDatasourcesFromApplication
// removing the service_dependencies row (DB) and the downstream service pod completing its
// async teardown: during that window the pod still returns the connector with status=
// "delete pending", and without this filter it would reappear in the list response.
// Returns the number of entries removed.
func filterServiceDeletionPendingDatasources(serviceItems map[string]apimodels.ConnectorItem, ownedIDs []uuid.UUID) int {
	owned := make(map[string]struct{}, len(ownedIDs))
	for _, id := range ownedIDs {
		owned[id.String()] = struct{}{}
	}

	dropped := 0
	for idStr := range serviceItems {
		if _, ok := owned[idStr]; !ok {
			delete(serviceItems, idStr)
			dropped++
		}
	}

	return dropped
}

// buildDatasourcePage bulk-fetches the DB connector rows for the IDs in serviceItems and
// assembles the slice of ApplicationDatasourceItem for the current page, preserving the
// status-based order given by order (IDs absent from serviceItems are skipped).
// IDs in serviceItems are UUIDs stored by this service, so no parse-error handling is needed.
func (s *DatasourceService) buildDatasourcePage(ctx context.Context, baseURL string, serviceItems map[string]apimodels.ConnectorItem, order []string) ([]apimodels.ApplicationDatasourceItem, error) {
	ids := make([]uuid.UUID, 0, len(serviceItems))
	for idStr := range serviceItems {
		ids = append(ids, uuid.MustParse(idStr))
	}

	dbConnectors, err := s.connectorRepo.GetByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch connector details: %w", err)
	}

	items := make([]apimodels.ApplicationDatasourceItem, 0, len(serviceItems))
	for _, idStr := range order {
		serviceConn, ok := serviceItems[idStr]
		if !ok {
			continue
		}

		item := s.buildApplicationDatasourceItem(uuid.MustParse(serviceConn.ID), serviceConn, baseURL, dbConnectors)
		items = append(items, *item)
	}

	return items, nil
}

// buildApplicationDatasourceItem assembles one ApplicationDatasourceItem from the pre-fetched
// service connector entry and the pre-fetched DB connector map — no additional DB or HTTP calls.
func (s *DatasourceService) buildApplicationDatasourceItem(connectorID uuid.UUID, serviceConn apimodels.ConnectorItem, baseURL string, dbConnectors map[uuid.UUID]dbmodels.Connector) *apimodels.ApplicationDatasourceItem {
	item := &apimodels.ApplicationDatasourceItem{
		ID:             connectorID.String(),
		Status:         serviceConn.SyncStatus,
		ServiceDetails: serviceConn.ServiceDetails,
		Message:        serviceConn.Message,
	}

	if baseURL == "" {
		item.Status = "unknown"
		item.ErrMsg = "no api endpoint registered for this service"
	}

	connector, found := dbConnectors[connectorID]
	if found {
		item.Name = connector.Name

		providerName := connector.Provider
		if catalogConn, loadErr := s.catalogProvider.LoadConnector(catalogconstants.ConnectorTypeDatasource, connector.Provider); loadErr == nil {
			providerName = catalogConn.Name
		}

		item.Provider = apimodels.DatasourceProviderInfo{
			ID:   connector.Provider,
			Name: providerName,
		}
	}

	return item
}

// GetDatasourceData executes generic data queries for supported datasource providers.
func (s *DatasourceService) GetDatasourceData(
	ctx context.Context,
	datasourceID uuid.UUID,
	req apimodels.DatasourceDataRequest,
) (*apimodels.DatasourceDataResponse, error) {
	conn, err := s.loadConnector(ctx, datasourceID)
	if err != nil {
		return nil, err
	}

	if req.CreatedBy != "" && conn.CreatedBy != req.CreatedBy {
		return nil, validators.Forbidden("user does not own this datasource")
	}

	dataProvider, ok := s.dataProviders[conn.Provider]
	if !ok || dataProvider == nil {
		return nil, &ValidationError{
			Code:    http.StatusBadRequest,
			Message: fmt.Sprintf("Datasource provider %q does not support the data query API", conn.Provider),
		}
	}

	if err := dataProvider.ValidateDataRequest(ctx, req); err != nil {
		return nil, err
	}

	decryptedParams, err := s.decryptedConnectionDetails(ctx, conn)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt connection metadata: %w", err)
	}

	ctxTimeout, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()

	result, err := dataProvider.FetchData(ctxTimeout, decryptedParams, req)
	if err != nil {
		return nil, err
	}

	return &apimodels.DatasourceDataResponse{
		DatasourceID: conn.ID,
		Provider:     conn.Provider,
		Type:         req.Type,
		Metadata:     result.Metadata,
		Data:         result.Data,
	}, nil
}

// Made with Bob
