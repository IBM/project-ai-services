package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/models/helpers"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	cliHelpers "github.com/project-ai-services/ai-services/internal/pkg/cli/helpers"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

// CatalogHandler handles catalog-related HTTP requests.
type CatalogHandler struct {
	provider *catalog.CatalogProvider
}

// NewCatalogHandler creates a new catalog handler backed by the given provider.
func NewCatalogHandler(provider *catalog.CatalogProvider) *CatalogHandler {
	return &CatalogHandler{provider: provider}
}

// ListArchitectures godoc
//
//	@Summary		List available architectures
//	@Description	Retrieves a list of all available architecture templates with summary information
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{array}		types.ArchitectureSummary
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/architectures [get]
func (h *CatalogHandler) ListArchitectures(c *gin.Context) {
	architectures, err := h.provider.ListArchitectures()
	if err != nil {
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to list architectures: %v", err),
		})

		return
	}

	// Convert to summaries
	summaries := make([]types.ArchitectureSummary, len(architectures))
	for i, arch := range architectures {
		summaries[i] = catalog.ToArchitectureSummary(&arch)
	}

	c.JSON(http.StatusOK, summaries)
}

// GetArchitectureDetails godoc
//
//	@Summary		Get architecture details
//	@Description	Retrieves detailed information about a specific architecture template
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Architecture template ID (e.g., 'rag')"
//	@Success		200	{object}	types.Architecture
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404	{object}	ErrorResponse	"Architecture not found"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/architectures/{id} [get]
func (h *CatalogHandler) GetArchitectureDetails(c *gin.Context) {
	id := c.Param("id")

	architecture, err := h.provider.LoadArchitecture(id)
	if err != nil {
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error: fmt.Sprintf("Architecture '%s' not found: %v", id, err),
		})

		return
	}

	c.JSON(http.StatusOK, architecture)
}

// ListServices godoc
//
//	@Summary		List available services
//	@Description	Retrieves a list of all deployable service templates. Dependency-only services are excluded from this list. Returns service summaries including standalone flag without endpoints and pod templates.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{array}		types.ServiceSummary
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/services [get]
func (h *CatalogHandler) ListServices(c *gin.Context) {
	provider, err := h.provider.WithRuntime(string(vars.RuntimeFactory.GetRuntimeType()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to resolve runtime: %v", err),
		})

		return
	}

	servicesList, err := provider.ListServicesWithRuntime()
	if err != nil {
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to list services: %v", err),
		})

		return
	}

	// Convert to summaries (exclude endpoints and pod_templates)
	summaries := make([]types.ServiceSummary, len(servicesList))
	for i, svc := range servicesList {
		summaries[i] = catalog.ToServiceSummary(&svc)
	}

	c.JSON(http.StatusOK, summaries)
}

// GetServiceDetails godoc
//
//	@Summary		Get service details
//	@Description	Retrieves detailed information about a specific service template
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Service template ID (e.g., 'summarize')"
//	@Success		200	{object}	types.Service
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404	{object}	ErrorResponse	"Service not found"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/services/{id} [get]
func (h *CatalogHandler) GetServiceDetails(c *gin.Context) {
	id := c.Param("id")

	service, err := h.provider.LoadService(id)
	if err != nil {
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error: fmt.Sprintf("Service '%s' not found: %v", id, err),
		})

		return
	}

	c.JSON(http.StatusOK, service)
}

// GetArchitectureDeployOptions godoc
//
//	@Summary		Get architecture deploy options
//	@Description	Retrieves available providers and dependency rules for all services and their components within an architecture
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"Architecture ID (e.g., 'rag')"
//	@Param			runtime	query		string	false	"Target runtime type: 'podman' or 'openshift'. Defaults to server runtime when absent."
//	@Success		200		{object}	types.DeployOptionsArchitecture
//	@Failure		400		{object}	ErrorResponse	"Invalid runtime parameter"
//	@Failure		401		{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404		{object}	ErrorResponse	"Architecture not found"
//	@Failure		500		{object}	ErrorResponse	"Internal Server Error"
//	@Router			/architectures/{id}/deploy-options [get]
func (h *CatalogHandler) GetArchitectureDeployOptions(c *gin.Context) {
	architectureID := c.Param("id")

	rt, err := resolveRuntimeParam(c.Query("runtime"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	provider, err := h.provider.WithRuntime(rt)
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	deployOptions, err := provider.GetArchitectureDeployOptions(c.Request.Context(), architectureID)
	if err != nil {
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error: fmt.Sprintf("Failed to get deploy options for architecture '%s': %v", architectureID, err),
		})

		return
	}

	c.JSON(http.StatusOK, deployOptions)
}

// GetServiceDeployOptions godoc
//
//	@Summary		Get service deploy options
//	@Description	Retrieves available providers and dependency rules for a specific service
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"Service ID (e.g., 'digitize', 'chat')"
//	@Param			runtime	query		string	false	"Target runtime type: 'podman' or 'openshift'. Defaults to server runtime when absent."
//	@Success		200		{object}	types.DeployOptionsService
//	@Failure		400		{object}	ErrorResponse	"Invalid runtime parameter"
//	@Failure		401		{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404		{object}	ErrorResponse	"Service not found"
//	@Failure		500		{object}	ErrorResponse	"Internal Server Error"
//	@Router			/services/{id}/deploy-options [get]
func (h *CatalogHandler) GetServiceDeployOptions(c *gin.Context) {
	serviceID := c.Param("id")

	rt, err := resolveRuntimeParam(c.Query("runtime"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	provider, err := h.provider.WithRuntime(rt)
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	deployOptions, err := provider.GetServiceDeployOptions(c.Request.Context(), serviceID)
	if err != nil {
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error: fmt.Sprintf("Failed to get deploy options for service '%s': %v", serviceID, err),
		})

		return
	}

	c.JSON(http.StatusOK, deployOptions)
}

// ListModels godoc
//
//	@Summary		List catalog models
//	@Description	Lists every deployable model of the catalog, once per model id, sorted by id, with the providers that serve it. Covers the models of local model components and of remote model connectors.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			deployment_type	query		string	false	"Only models served by providers of this deployment type: 'local' or 'remote'. The providers of each model are narrowed to that type. Omit for all."
//	@Param			component_type	query		string	false	"Only models of this role: 'llm', 'embedding' or 'reranker'. Omit for all."
//	@Success		200				{array}		types.ModelCatalogEntry
//	@Failure		400				{object}	ErrorResponse	"Invalid deployment_type or component_type"
//	@Failure		401				{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		500				{object}	ErrorResponse	"Internal Server Error"
//	@Router			/catalog/models [get]
func (h *CatalogHandler) ListModels(c *gin.Context) {
	deploymentType := constants.DeploymentType(c.Query("deployment_type"))
	switch deploymentType {
	case "", constants.DeploymentTypeLocal, constants.DeploymentTypeRemote:
	default:
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "deployment_type must be 'local' or 'remote'"})

		return
	}

	componentType := c.Query("component_type")
	if componentType != "" {
		if err := helpers.New(h.provider).ValidateType(componentType); err != nil {
			c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

			return
		}
	}

	entries, err := h.provider.ListModelCatalog(deploymentType, componentType)
	if err != nil {
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to list catalog models: %v", err),
		})

		return
	}

	slices.SortFunc(entries, func(a, b types.ModelCatalogEntry) int { return strings.Compare(a.ID, b.ID) })

	c.JSON(http.StatusOK, entries)
}

// GetCatalogModel godoc
//
//	@Summary		Get a catalog model
//	@Description	Returns one model of the catalog with the providers that serve it, its license and its about details.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"URL-encoded model id, e.g. 'ibm-granite%2Fgranite-3.3-8b-instruct'"
//	@Success		200	{object}	types.ModelDetail
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404	{object}	ErrorResponse	"Model not found in catalog"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/catalog/models/{id} [get]
func (h *CatalogHandler) GetCatalogModel(c *gin.Context) {
	modelID := c.Param("id")

	model, err := h.provider.GetModel(modelID)
	if err != nil {
		if errors.Is(err, catalog.ErrModelNotFound) {
			c.JSON(http.StatusNotFound, ErrorResponse{Error: err.Error()})

			return
		}

		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to get model '%s': %v", modelID, err),
		})

		return
	}

	c.JSON(http.StatusOK, model)
}

// GetModelDeployOptions godoc
//
//	@Summary		Get model deploy options
//	@Description	Lists the providers a catalog model can be deployed with. Local providers include the model's hardware profiles; remote providers include a link to their settings schema.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id			path		string	true	"URL-encoded model id, e.g. 'ibm-granite%2Fgranite-3.3-8b-instruct'"
//	@Param			provider_id	query		string	false	"Return only this provider (e.g., 'vllm-spyre')"
//	@Param			runtime		query		string	false	"Target runtime type: 'podman' or 'openshift'. Defaults to server runtime when absent."
//	@Success		200			{object}	types.ModelDeployOptions
//	@Failure		400			{object}	ErrorResponse	"Invalid runtime parameter"
//	@Failure		401			{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404			{object}	ErrorResponse	"Model not found in catalog"
//	@Failure		500			{object}	ErrorResponse	"Internal Server Error"
//	@Router			/catalog/models/{id}/deploy-options [get]
func (h *CatalogHandler) GetModelDeployOptions(c *gin.Context) {
	modelID := c.Param("id")

	rt, err := resolveRuntimeParam(c.Query("runtime"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	provider, err := h.provider.WithRuntime(rt)
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	deployOptions, err := provider.GetModelDeployOptions(c.Request.Context(), modelID, c.Query("provider_id"))
	if errors.Is(err, catalog.ErrModelNotFound) {
		c.JSON(http.StatusNotFound, ErrorResponse{Error: err.Error()})

		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to get deploy options for model '%s': %v", modelID, err),
		})

		return
	}

	c.JSON(http.StatusOK, deployOptions)
}

// ModelDownloadResponse is returned once a catalog model has been downloaded.
type ModelDownloadResponse struct {
	ID  string `json:"id"`
	Dir string `json:"dir"`
}

// DownloadCatalogModel godoc
//
//	@Summary		Download a catalog model
//	@Description	Downloads the weights of a catalog model that can be deployed locally, like 'ai-services model download'. The request returns once the download has finished.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"URL-encoded model id, e.g. 'BAAI%2Fbge-reranker-v2-m3'"
//	@Param			dir	query		string	false	"Absolute path of an existing, writable directory to download into. Defaults to the models directory."
//	@Success		200	{object}	ModelDownloadResponse
//	@Failure		400	{object}	ErrorResponse	"Invalid dir, or the model is not served by a local provider"
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404	{object}	ErrorResponse	"Model not found in catalog"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/catalog/models/{id}/download [post]
func (h *CatalogHandler) DownloadCatalogModel(c *gin.Context) {
	modelID := c.Param("id")

	dir := c.Query("dir")
	if dir == "" {
		dir = utils.GetModelsPath()
	} else if !filepath.IsAbs(dir) {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "dir must be an absolute path"})

		return
	}
	dir = filepath.Clean(dir)

	model, err := h.provider.GetModel(modelID)
	if errors.Is(err, catalog.ErrModelNotFound) {
		c.JSON(http.StatusNotFound, ErrorResponse{Error: err.Error()})

		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to get model '%s': %v", modelID, err),
		})

		return
	}

	if !slices.ContainsFunc(model.Providers, func(p types.ModelCatalogProvider) bool {
		return p.DeploymentType == constants.DeploymentTypeLocal
	}) {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("model '%s' is not served by a local provider and cannot be downloaded", modelID),
		})

		return
	}

	// The server runs in a container as a non-root user, so it cannot probe the host's models
	// directory for write access (the CLI's DownloadModel does). The download container does the
	// writing, so it is run directly, as the deployment path does.
	if err := cliHelpers.DownloadModelContainer(c.Request.Context(), model.ID, dir); err != nil {
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to download model '%s': %v", model.ID, err),
		})

		return
	}

	c.JSON(http.StatusOK, ModelDownloadResponse{ID: model.ID, Dir: dir})
}

// GetComponentProviderParams godoc
//
//	@Summary		Get component provider parameters
//	@Description	Retrieves the configuration schema (JSON Schema) for a specific provider within a component type. Returns a JSON Schema object with properties that may include x-data-id for fields that should be populated from metadata specifications.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			component_type	path		string					true	"Component type (e.g., 'vector_db', 'llm', 'embedding', 'reranker')"
//	@Param			provider_id		path		string					true	"Provider identifier (e.g., 'opensearch', 'vllm', 'watsonx')"
//	@Param			runtime			query		string					false	"Target runtime type: 'podman' or 'openshift'. Defaults to server runtime when absent."
//	@Success		200				{object}	map[string]interface{}	"JSON Schema object with $schema, type, and properties. Properties may include x-data-id field indicating data should be populated from metadata specifications (e.g., supported_models)"
//	@Failure		400				{object}	ErrorResponse			"Bad Request - Invalid component_type, provider_id, or runtime parameter"
//	@Failure		401				{object}	ErrorResponse			"Unauthorized - Invalid or missing access token"
//	@Failure		404				{object}	ErrorResponse			"Component type or provider not found"
//	@Failure		500				{object}	ErrorResponse			"Internal Server Error"
//	@Router			/components/{component_type}/providers/{provider_id}/params [get]
func (h *CatalogHandler) GetComponentProviderParams(c *gin.Context) {
	componentType := c.Param("component_type")
	providerID := c.Param("provider_id")

	rt, err := resolveRuntimeParam(c.Query("runtime"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	provider, err := h.provider.WithRuntime(rt)
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	schema, err := provider.GetComponentProviderParams(c.Request.Context(), componentType, providerID)
	if err != nil {
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error: fmt.Sprintf("Failed to get parameters for provider '%s/%s': %v", componentType, providerID, err),
		})

		return
	}

	c.JSON(http.StatusOK, schema)
}

// ListConnectorProviders godoc
//
//	@Summary		List connector providers
//	@Description	Returns registered providers. When type is supplied only that type is returned; omitting it returns all providers across all connector types. When service_type is supplied, filters providers compatible with the specified service.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			type			query		string					false	"Filter by connector type (e.g. 'datasource'). Omit to return all types."
//	@Param			service_type	query		string					false	"Filter by service catalog ID (e.g. 'digitize')"
//	@Success		200				{array}		types.ConnectorResponse	"List of providers"
//	@Failure		401				{object}	ErrorResponse			"Unauthorized"
//	@Failure		404				{object}	ErrorResponse			"Connector type or service not found"
//	@Router			/connectors [get]
func (h *CatalogHandler) serviceAllowedProviders(serviceType string) ([]string, bool, int, error) {
	if serviceType == "" {
		return nil, false, http.StatusOK, nil
	}

	svc, err := h.provider.LoadService(serviceType)
	if err != nil {
		return nil, false, http.StatusNotFound, fmt.Errorf("service %q not found", serviceType)
	}

	if svc.Datasource == nil {
		return nil, true, http.StatusOK, nil
	}

	return svc.Datasource.SupportedProviders, false, http.StatusOK, nil
}

func (h *CatalogHandler) ListConnectorProviders(c *gin.Context) {
	allowed, emptyResult, code, err := h.serviceAllowedProviders(c.Query("service_type"))
	if err != nil {
		c.JSON(code, ErrorResponse{Error: err.Error()})

		return
	}

	if emptyResult {
		c.JSON(http.StatusOK, []types.ConnectorResponse{})

		return
	}

	connectorType := c.Query("type")

	var connectors []*types.Connector
	if connectorType == "" {
		connectors = h.provider.ListAllConnectors()
	} else {
		var listErr error
		connectors, listErr = h.provider.ListConnectors(connectorType)
		if listErr != nil {
			c.JSON(http.StatusNotFound, ErrorResponse{
				Error: fmt.Sprintf("connector type %q not found", connectorType),
			})

			return
		}
	}

	response := make([]types.ConnectorResponse, 0, len(connectors))
	for _, conn := range connectors {
		if len(allowed) == 0 || slices.Contains(allowed, conn.ID) {
			response = append(response, types.ToConnectorResponse(conn))
		}
	}

	c.JSON(http.StatusOK, response)
}

// GetConnectorProviderParams godoc
//
//	@Summary		Get connector provider parameters
//	@Description	Returns the JSON Schema for the configuration parameters of a specific connector provider.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			connector_type	path		string					true	"Connector type (e.g. 'datasource')"
//	@Param			provider_id		path		string					true	"Provider identifier (e.g. 'object_storage', 'file_system')"
//	@Success		200				{object}	map[string]interface{}	"JSON Schema for the provider's configuration"
//	@Failure		401				{object}	ErrorResponse			"Unauthorized"
//	@Failure		404				{object}	ErrorResponse			"Connector type or provider not found"
//	@Router			/connectors/{connector_type}/providers/{provider_id}/params [get]
func (h *CatalogHandler) GetConnectorProviderParams(c *gin.Context) {
	connectorType := c.Param("connector_type")
	providerID := c.Param("provider_id")

	raw, err := h.provider.GetConnectorProviderParams(c.Request.Context(), connectorType, providerID)
	if err != nil {
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error: fmt.Sprintf("Failed to get parameters for provider '%s/%s': %v", connectorType, providerID, err),
		})

		return
	}

	// Write the raw JSON bytes directly so the property order defined in schema.json is preserved.
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

// GetServiceParams godoc
//
//	@Summary		Get service parameters
//	@Description	Retrieves the configuration schema (JSON Schema) for a specific service. Returns a JSON Schema object with properties that define the service's configurable parameters.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string					true	"Service ID (e.g., 'chat', 'digitize', 'similarity')"
//	@Param			runtime	query		string					false	"Target runtime type: 'podman' or 'openshift'. Defaults to server runtime when absent."
//	@Success		200		{object}	map[string]interface{}	"JSON Schema object with $schema, type, and properties defining service parameters"
//	@Failure		400		{object}	ErrorResponse			"Bad Request - Invalid service ID or runtime parameter"
//	@Failure		401		{object}	ErrorResponse			"Unauthorized - Invalid or missing access token"
//	@Failure		404		{object}	ErrorResponse			"Service not found"
//	@Failure		500		{object}	ErrorResponse			"Internal Server Error"
//	@Router			/services/{id}/params [get]
func (h *CatalogHandler) GetServiceParams(c *gin.Context) {
	serviceID := c.Param("id")

	rt, err := resolveRuntimeParam(c.Query("runtime"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	provider, err := h.provider.WithRuntime(rt)
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	raw, err := provider.GetServiceParamsRaw(c.Request.Context(), serviceID)
	if err != nil {
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error: fmt.Sprintf("Failed to get parameters for service '%s': %v", serviceID, err),
		})

		return
	}

	// Write the raw JSON bytes directly so the property order defined in values.schema.json is preserved.
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

// GetServiceImages godoc
//
//	@Summary		Get service images
//	@Description	Returns the complete list of container images required to deploy a service and all its component dependencies.
//	@Description	The response always includes catalog asset images (the tool image used for housekeeping tasks
//	@Description	and the catalog infrastructure images for the catalog service itself).
//	@Description	Both embedded (built-in) and custom bundle services are supported.
//	@Description	Not supported on OpenShift deployments.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string			true	"Service ID (e.g., 'chat', 'digitize', 'summarize')"
//	@Success		200	{array}		string			"List of container image references"
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404	{object}	ErrorResponse	"Service not found"
//	@Failure		422	{object}	ErrorResponse	"Not supported on OpenShift deployments"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/services/{id}/images [get]
func (h *CatalogHandler) GetServiceImages(c *gin.Context) {
	if vars.RuntimeFactory.GetRuntimeType() == runtimeTypes.RuntimeTypeOpenShift {
		c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
			Error: "this endpoint is not supported on OpenShift deployments",
		})

		return
	}

	id := c.Param("id")

	images, err := h.provider.GetServiceImages(c.Request.Context(), id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, catalog.ErrCatalogItemNotFound) {
			status = http.StatusNotFound
		}

		c.JSON(status, ErrorResponse{
			Error: fmt.Sprintf("Failed to get images for service '%s': %v", id, err),
		})

		return
	}

	c.JSON(http.StatusOK, images)
}

// GetArchitectureImages godoc
//
//	@Summary		Get architecture images
//	@Description	Returns the complete list of container images required to deploy an architecture and all its services and component dependencies.
//	@Description	The response always includes catalog asset images (the tool image used for housekeeping tasks
//	@Description	and the catalog infrastructure images for the catalog service itself).
//	@Description	Both embedded (built-in) and custom bundle architectures are supported.
//	@Description	Not supported on OpenShift deployments.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string			true	"Architecture ID (e.g., 'rag')"
//	@Success		200	{array}		string			"List of container image references"
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404	{object}	ErrorResponse	"Architecture not found"
//	@Failure		422	{object}	ErrorResponse	"Not supported on OpenShift deployments"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/architectures/{id}/images [get]
func (h *CatalogHandler) GetArchitectureImages(c *gin.Context) {
	if vars.RuntimeFactory.GetRuntimeType() == runtimeTypes.RuntimeTypeOpenShift {
		c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
			Error: "this endpoint is not supported on OpenShift deployments",
		})

		return
	}

	id := c.Param("id")

	images, err := h.provider.GetArchitectureImages(c.Request.Context(), id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, catalog.ErrCatalogItemNotFound) {
			status = http.StatusNotFound
		}

		c.JSON(status, ErrorResponse{
			Error: fmt.Sprintf("Failed to get images for architecture '%s': %v", id, err),
		})

		return
	}

	c.JSON(http.StatusOK, images)
}

// GetServiceModels godoc
//
//	@Summary		Get models for a service
//	@Description	Returns all unique model names referenced in the schema of a service's component dependencies
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string			true	"Service ID (e.g., 'chat', 'digitize')"
//	@Success		200	{array}		string			"List of unique model names"
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404	{object}	ErrorResponse	"Service not found"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/services/{id}/models [get]
func (h *CatalogHandler) GetServiceModels(c *gin.Context) {
	id := c.Param("id")
	excludeProviders := parseExcludeProviders(c)

	models, err := h.provider.GetServiceModels(c.Request.Context(), id, excludeProviders...)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, catalog.ErrCatalogItemNotFound) {
			status = http.StatusNotFound
		}

		c.JSON(status, ErrorResponse{
			Error: fmt.Sprintf("Failed to get models for service '%s': %v", id, err),
		})

		return
	}

	c.JSON(http.StatusOK, models)
}

// GetArchitectureModels godoc
//
//	@Summary		Get models for an architecture
//	@Description	Returns all unique model names referenced in the schemas of all component dependencies across every service in the architecture
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string			true	"Architecture ID (e.g., 'rag')"
//	@Success		200	{array}		string			"List of unique model names"
//	@Failure		401	{object}	ErrorResponse	"Unauthorized - Invalid or missing access token"
//	@Failure		404	{object}	ErrorResponse	"Architecture not found"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/architectures/{id}/models [get]
func (h *CatalogHandler) GetArchitectureModels(c *gin.Context) {
	id := c.Param("id")
	excludeProviders := parseExcludeProviders(c)

	models, err := h.provider.GetArchitectureModels(c.Request.Context(), id, excludeProviders...)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, catalog.ErrCatalogItemNotFound) {
			status = http.StatusNotFound
		}

		c.JSON(status, ErrorResponse{
			Error: fmt.Sprintf("Failed to get models for architecture '%s': %v", id, err),
		})

		return
	}

	c.JSON(http.StatusOK, models)
}

// parseExcludeProviders reads the comma-separated ?exclude_providers= query
// parameter and returns a slice of provider IDs to exclude from model results.
func parseExcludeProviders(c *gin.Context) []string {
	raw := c.Query("exclude_providers")
	if raw == "" {
		return nil
	}

	var result []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			result = append(result, p)
		}
	}

	return result
}

// GetServiceSteps godoc
//
//	@Summary		Get steps files for a service
//	@Description	Returns all files under the service's steps directory for the requested runtime
//	@Description	(e.g. info.md, next.md, vars_file.yaml). Both embedded and custom bundle services
//	@Description	are supported. The response is a JSON object keyed by filename with the raw file
//	@Description	content as a string value.
//	@Tags			Catalog
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string				true	"Service ID (e.g., 'chat', 'digitize')"
//	@Param			runtime	query		string				false	"Runtime type: 'podman' or 'openshift' (default: podman)"
//	@Success		200		{object}	map[string]string	"Map of filename to raw file content"
//	@Failure		400		{object}	ErrorResponse		"Invalid runtime value"
//	@Failure		401		{object}	ErrorResponse		"Unauthorized - Invalid or missing access token"
//	@Failure		404		{object}	ErrorResponse		"Service not found"
//	@Failure		500		{object}	ErrorResponse		"Internal Server Error"
//	@Router			/services/{id}/steps [get]
func (h *CatalogHandler) GetServiceSteps(c *gin.Context) {
	id := c.Param("id")

	runtimeParam := c.DefaultQuery("runtime", string(runtimeTypes.RuntimeTypePodman))
	rt := runtimeTypes.RuntimeType(runtimeParam)

	if !rt.Valid() {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("invalid runtime %q: must be 'podman' or 'openshift'", runtimeParam),
		})

		return
	}

	provider, err := h.provider.WithRuntime(rt.String())
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: err.Error(),
		})

		return
	}

	files, err := provider.GetServiceSteps(id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, catalog.ErrCatalogItemNotFound) {
			status = http.StatusNotFound
		}

		c.JSON(status, ErrorResponse{
			Error: fmt.Sprintf("Failed to get steps for service '%s': %v", id, err),
		})

		return
	}

	// Convert []byte values to strings for JSON serialisation.
	result := make(map[string]string, len(files))
	for name, content := range files {
		result[name] = string(content)
	}

	c.JSON(http.StatusOK, result)
}

// ErrorResponse represents an error response.
type ErrorResponse struct {
	Error string `json:"error"`
}

// parsePagination reads the page and page_size query parameters and validates them, applying the
// defaults. A non-numeric value is read as 0 and falls back to the default.
func parsePagination(c *gin.Context) (page, pageSize int, err error) {
	page, _ = strconv.Atoi(c.Query("page"))
	pageSize, _ = strconv.Atoi(c.Query("page_size"))

	return repository.ValidatePaginationParams(page, pageSize)
}

// resolveRuntimeParam validates the optional ?runtime= query parameter.
// When raw is empty, the server's local runtime is returned.
// When raw is non-empty, it must be "podman" or "openshift"; any other value
// returns an error so the handler can respond with HTTP 400.
func resolveRuntimeParam(raw string) (string, error) {
	if raw == "" {
		return string(vars.RuntimeFactory.GetRuntimeType()), nil
	}

	rt := runtimeTypes.RuntimeType(raw)
	if !rt.Valid() {
		return "", fmt.Errorf("invalid runtime %q: must be %q or %q",
			raw, runtimeTypes.RuntimeTypePodman, runtimeTypes.RuntimeTypeOpenShift)
	}

	return string(rt), nil
}

// Made with Bob
