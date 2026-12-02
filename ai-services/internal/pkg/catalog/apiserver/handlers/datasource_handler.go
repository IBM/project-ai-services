package handlers

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/middleware"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository"
	dbmodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	catalogtypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

// DatasourceHandler handles datasource connector HTTP requests.
type DatasourceHandler struct {
	datasourceSvc repository.DatasourceServiceInterface
}

// NewDatasourceHandler creates a new DatasourceHandler.
func NewDatasourceHandler(datasourceSvc repository.DatasourceServiceInterface) *DatasourceHandler {
	return &DatasourceHandler{datasourceSvc: datasourceSvc}
}

// CreateDatasource godoc
//
//	@Summary		Create datasource connector
//	@Description	Validates the request, tests the connection, encrypts credentials, and persists a new datasource connector. Returns 422 if the connection test fails.
//	@Tags			Datasources
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			request	body		models.CreateDatasourceRequest	true	"Datasource creation request"
//	@Success		201		{object}	models.CreateDatasourceResponse	"Datasource created"
//	@Failure		400		{object}	ErrorResponse					"Invalid request body or validation errors"
//	@Failure		401		{object}	ErrorResponse					"Unauthorized"
//	@Failure		404		{object}	ErrorResponse					"Provider not found in catalog"
//	@Failure		409		{object}	ErrorResponse					"Datasource name already exists"
//	@Failure		422		{object}	ErrorResponse					"Connection test failed"
//	@Failure		500		{object}	ErrorResponse					"Internal Server Error"
//	@Router			/datasources [post]
func (h *DatasourceHandler) CreateDatasource(c *gin.Context) {
	var req models.CreateDatasourceRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid request body: %v", err),
		})

		return
	}

	// Extract authenticated user from context.
	userID := c.GetString(middleware.CtxUserIDKey)
	if userID == "" {
		c.JSON(http.StatusUnauthorized, ErrorResponse{
			Error: "Unauthorized: user ID not found in context",
		})

		return
	}

	req.CreatedBy = userID

	resp, err := h.datasourceSvc.CreateDatasource(c.Request.Context(), req)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to create datasource: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: fmt.Sprintf("Failed to create datasource: %v", err),
		})

		return
	}

	c.JSON(http.StatusCreated, resp)
}

// GetDatasource godoc
//
//	@Summary		Get a single datasource connector
//	@Description	Returns the full details of a datasource connector including non-sensitive metadata and the list of connected services enriched with live sync state from each service's Digitize pod.
//	@Tags			Datasources
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string							true	"Datasource UUID"
//	@Success		200	{object}	models.GetDatasourceResponse	"Datasource detail"
//	@Failure		400	{object}	ErrorResponse					"Invalid UUID format"
//	@Failure		401	{object}	ErrorResponse					"Unauthorized"
//	@Failure		404	{object}	ErrorResponse					"Datasource not found"
//	@Failure		500	{object}	ErrorResponse					"Internal Server Error"
//	@Router			/datasources/{id} [get]
func (h *DatasourceHandler) GetDatasource(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid datasource ID format: %v", err),
		})

		return
	}

	resp, err := h.datasourceSvc.GetDatasource(c.Request.Context(), id)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to get datasource: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "Failed to get datasource",
		})

		return
	}

	c.JSON(http.StatusOK, resp)
}

// GetDatasourceData godoc
//
//	@Summary		Fetch datasource details or schema metadata
//	@Description	Queries a datasource connector dynamically for live data or schema metadata (e.g. tables, columns) without exposing credentials. Supported types depend on the provider. Only the owner of the datasource may query it. At most 1000 rows are returned per query; larger results are truncated.
//	@Tags			Datasources
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string							true	"Datasource UUID"
//	@Param			type	query		string							true	"Data/metadata type discriminator (e.g. tables, columns)"
//	@Param			table	query		string							false	"Target table name (required when type=columns)"
//	@Success		200		{object}	models.DatasourceDataResponse	"Datasource data"
//	@Failure		400		{object}	ErrorResponse					"Invalid request parameters or unsupported provider"
//	@Failure		401		{object}	ErrorResponse					"Unauthorized"
//	@Failure		403		{object}	ErrorResponse					"Datasource is owned by another user"
//	@Failure		404		{object}	ErrorResponse					"Datasource or table not found"
//	@Failure		422		{object}	ErrorResponse					"Failed to connect to target datasource"
//	@Failure		500		{object}	ErrorResponse					"Internal Server Error"
//	@Failure		504		{object}	ErrorResponse					"Datasource query timed out"
//	@Router			/datasources/{id}/data [get]
func (h *DatasourceHandler) GetDatasourceData(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid datasource ID format: %v", err),
		})

		return
	}

	var req models.DatasourceDataRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: "Invalid query parameters",
		})

		return
	}

	// Extract authenticated user from context.
	userID := c.GetString(middleware.CtxUserIDKey)
	if userID == "" {
		c.JSON(http.StatusUnauthorized, ErrorResponse{
			Error: "Unauthorized: user ID not found in context",
		})

		return
	}

	req.CreatedBy = userID

	resp, err := h.datasourceSvc.GetDatasourceData(c.Request.Context(), id, req)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to get datasource data: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "Failed to get datasource data",
		})

		return
	}

	c.JSON(http.StatusOK, resp)
}

// GetDatasourceApplications godoc
//
//	@Summary		Get connected applications for a datasource
//	@Description	Returns the list of applications currently connected to the given datasource, each enriched with live sync state fetched from its downstream service pod. Sync-state fetch failures degrade gracefully — the application entry is still returned with sync_status set to "unknown".
//	@Tags			Datasources
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string									true	"Datasource UUID"
//	@Success		200	{object}	models.DatasourceApplicationsResponse	"Connected applications with live sync state"
//	@Failure		400	{object}	ErrorResponse							"Invalid UUID format"
//	@Failure		401	{object}	ErrorResponse							"Unauthorized"
//	@Failure		404	{object}	ErrorResponse							"Datasource not found"
//	@Failure		500	{object}	ErrorResponse							"Internal Server Error"
//	@Router			/datasources/{id}/applications [get]
func (h *DatasourceHandler) GetDatasourceApplications(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid datasource ID format: %v", err),
		})

		return
	}

	resp, err := h.datasourceSvc.GetDatasourceApplications(c.Request.Context(), id)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to get datasource applications: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "Failed to get datasource applications",
		})

		return
	}

	c.JSON(http.StatusOK, resp)
}

// DeleteDatasource godoc
//
//	@Summary		Delete datasource connector
//	@Description	Deletes a datasource connector by ID. Returns 409 Conflict if the connector is still linked to one or more applications.
//	@Tags			Datasources
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path	string	true	"Datasource connector ID (UUID)"
//	@Success		204	"Datasource deleted"
//	@Failure		400	{object}	ErrorResponse	"Invalid connector ID format"
//	@Failure		401	{object}	ErrorResponse	"Unauthorized"
//	@Failure		404	{object}	ErrorResponse	"Datasource not found"
//	@Failure		409	{object}	ErrorResponse	"Datasource is connected to one or more applications"
//	@Failure		500	{object}	ErrorResponse	"Internal Server Error"
//	@Router			/datasources/{id} [delete]
func (h *DatasourceHandler) DeleteDatasource(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "Invalid datasource ID format"})

		return
	}

	if err := h.datasourceSvc.DeleteDatasource(c.Request.Context(), id); err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to delete datasource: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{Error: "internal server error"})

		return
	}

	c.Status(http.StatusNoContent)
}

// ListDatasources godoc
//
//	@Summary		List datasource connectors
//	@Description	Returns a paginated list of datasource connectors with optional filters by status, provider, and service compatibility.
//	@Tags			Datasources
//	@Produce		json
//	@Security		BearerAuth
//	@Param			page			query		int		false	"Page number (1-indexed)"				default(1)
//	@Param			page_size		query		int		false	"Number of items per page (max: 100)"	default(20)
//	@Param			status			query		string	false	"Filter by status: 'connected' or 'offline'"
//	@Param			provider		query		string	false	"Filter by provider ID (e.g. 'object_storage', 'file_system')"
//	@Param			service_type	query		string	false	"Filter by service catalog ID (e.g. 'digitize')"
//	@Param			q				query		string	false	"Case-insensitive substring search on datasource name"
//	@Success		200				{object}	models.DatasourceListResponse
//	@Failure		400				{object}	ErrorResponse	"Invalid query parameters"
//	@Failure		401				{object}	ErrorResponse	"Unauthorized"
//	@Failure		500				{object}	ErrorResponse	"Internal Server Error"
//	@Router			/datasources [get]
func (h *DatasourceHandler) ListDatasources(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	pageSize, _ := strconv.Atoi(c.Query("page_size"))

	page, pageSize, err := repository.ValidatePaginationParams(page, pageSize)
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	status := c.Query("status")
	if status != "" &&
		dbmodels.ConnectorStatus(status) != dbmodels.ConnectorStatusConnected &&
		dbmodels.ConnectorStatus(status) != dbmodels.ConnectorStatusOffline {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("status must be '%s' or '%s'", dbmodels.ConnectorStatusConnected, dbmodels.ConnectorStatusOffline),
		})

		return
	}

	req := models.ListDatasourcesRequest{
		Page:        page,
		PageSize:    pageSize,
		Status:      status,
		Provider:    c.Query("provider"),
		ServiceType: c.Query("service_type"),
		Search:      c.Query("q"),
	}

	resp, err := h.datasourceSvc.ListDatasources(c.Request.Context(), req)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to list datasources: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "Failed to list datasources",
		})

		return
	}

	c.JSON(http.StatusOK, resp)
}

// UpdateDatasource godoc
//
//	@Summary		Update datasource credentials
//	@Description	Updates the Authentication credential fields for a datasource as defined in the provider schema. Re-runs the connectivity test before saving. If any linked Digitize services cannot be notified, the datasource is still updated and the failures are listed in propagation_errors.
//	@Tags			Datasources
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string							true	"Datasource ID (UUID)"
//	@Param			request	body		models.UpdateDatasourceRequest	true	"Credential update request"
//	@Success		200		{object}	models.UpdateDatasourceResponse	"Datasource updated"
//	@Failure		400		{object}	ErrorResponse					"Invalid request body or invalid ID"
//	@Failure		401		{object}	ErrorResponse					"Unauthorized"
//	@Failure		404		{object}	ErrorResponse					"Datasource not found"
//	@Failure		422		{object}	ErrorResponse					"Connection test failed with new credentials"
//	@Failure		500		{object}	ErrorResponse					"Internal Server Error"
//	@Router			/datasources/{id} [put]
func (h *DatasourceHandler) UpdateDatasource(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid datasource ID format"})

		return
	}

	var req models.UpdateDatasourceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("invalid request body: %v", err),
		})

		return
	}

	resp, err := h.datasourceSvc.UpdateDatasource(c.Request.Context(), id, req)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to update datasource %s: %v", id, err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "failed to update datasource",
		})

		return
	}

	c.JSON(http.StatusOK, resp)
}

// ListApplicationDatasources godoc
//
//	@Summary		List application datasources
//	@Description	Returns a paginated list of datasource connectors linked to the given application, enriched with live sync state (status, files, last_sync, message) from each connector's Digitize pod.
//	@Tags			Applications
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id			path		string	true	"Application ID (UUID)"
//	@Param			page		query		int		false	"Page number (1-indexed)"				default(1)
//	@Param			page_size	query		int		false	"Number of items per page (max: 100)"	default(20)
//	@Param			q			query		string	false	"Case-insensitive substring search on datasource name"
//	@Success		200			{object}	models.ApplicationDatasourceListResponse
//	@Failure		400			{object}	ErrorResponse	"Invalid path parameter or query params"
//	@Failure		401			{object}	ErrorResponse	"Unauthorized"
//	@Failure		404			{object}	ErrorResponse	"Application not found"
//	@Failure		500			{object}	ErrorResponse	"Internal Server Error"
//	@Router			/applications/{id}/datasources [get]
func (h *DatasourceHandler) ListApplicationDatasources(c *gin.Context) {
	appID := c.Param("id")
	if _, err := uuid.Parse(appID); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid application ID format: %v", err),
		})

		return
	}

	page, _ := strconv.Atoi(c.Query("page"))
	pageSize, _ := strconv.Atoi(c.Query("page_size"))

	page, pageSize, err := repository.ValidatePaginationParams(page, pageSize)
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})

		return
	}

	req := models.ListApplicationDatasourcesRequest{
		ApplicationID: appID,
		Page:          page,
		PageSize:      pageSize,
		Search:        c.Query("q"),
	}

	resp, err := h.datasourceSvc.ListApplicationDatasources(c.Request.Context(), req)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to list application datasources: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "Failed to list application datasources",
		})

		return
	}

	c.JSON(http.StatusOK, resp)
}

// ConnectDatasourcesToApplication godoc
//
//	@Summary		Connect datasources to application
//	@Description	Links one or more datasource connectors to each eligible (Digitize) service in a running application. Each datasource is processed independently. Returns 204 when all succeed; returns 207 with per-datasource errors when one or more fail.
//	@Tags			Datasources
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path	string								true	"Application ID (UUID)"
//	@Param			request	body	models.ConnectDatasourcesRequest	true	"List of datasource IDs to connect"
//	@Success		204		"All datasources connected successfully"
//	@Success		207		{object}	models.ConnectDatasourcesResponse	"One or more datasources failed to connect"
//	@Failure		400		{object}	ErrorResponse						"Invalid request body"
//	@Failure		401		{object}	ErrorResponse						"Unauthorized"
//	@Failure		403		{object}	ErrorResponse						"User doesn't own this application"
//	@Failure		404		{object}	ErrorResponse						"Application or datasource not found"
//	@Failure		422		{object}	ErrorResponse						"No eligible running service found"
//	@Failure		500		{object}	ErrorResponse						"Internal Server Error"
//	@Router			/applications/{id}/datasources [put]
func (h *DatasourceHandler) ConnectDatasourcesToApplication(c *gin.Context) {
	applicationID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid application ID: %v", err),
		})

		return
	}

	// Extract authenticated user from context.
	userID := c.GetString(middleware.CtxUserIDKey)

	var req models.ConnectDatasourcesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid request body: %v", err),
		})

		return
	}

	datasourceIDs, parseErr := parseDatasourceIDs(req.DatasourceIDs)
	if parseErr != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: parseErr.Error()})

		return
	}

	resp, err := h.datasourceSvc.ConnectDatasourcesToApplication(c.Request.Context(), applicationID, userID, datasourceIDs, catalogtypes.EnforceAllowConnect)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to connect datasources to application: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "Failed to connect datasources to application",
		})

		return
	}

	if resp == nil {
		c.Status(http.StatusNoContent)

		return
	}

	c.JSON(http.StatusMultiStatus, resp)
}

// parseDatasourceIDs converts a slice of string UUIDs to []uuid.UUID.
// Returns an error describing the first invalid entry, if any.
func parseDatasourceIDs(ids []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(ids))

	for _, idStr := range ids {
		id, err := uuid.Parse(idStr)
		if err != nil {
			return nil, fmt.Errorf("invalid datasource ID %q: %v", idStr, err)
		}

		out = append(out, id)
	}

	return out, nil
}

// GetApplicationDatasource godoc
//
//	@Summary		Get datasource status for an application
//	@Description	Returns the catalog identity and live sync state of a datasource connected to the given application. Sync fields are sourced from the linked service and degrade gracefully to sync_status "unknown" when the service is unreachable.
//	@Tags			Datasources
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id				path		string									true	"Application ID (UUID)"
//	@Param			datasource_id	path		string									true	"Datasource connector ID (UUID)"
//	@Success		200				{object}	models.GetApplicationDatasourceResponse	"Datasource status"
//	@Failure		400				{object}	ErrorResponse							"Invalid UUID format"
//	@Failure		401				{object}	ErrorResponse							"Unauthorized"
//	@Failure		404				{object}	ErrorResponse							"Datasource not connected to this application"
//	@Failure		500				{object}	ErrorResponse							"Internal Server Error"
//	@Router			/applications/{id}/datasources/{datasource_id} [get]
func (h *DatasourceHandler) GetApplicationDatasource(c *gin.Context) {
	applicationID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("invalid application ID format: %v", err),
		})

		return
	}

	datasourceID, err := uuid.Parse(c.Param("datasource_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("invalid datasource ID format: %v", err),
		})

		return
	}

	resp, err := h.datasourceSvc.GetApplicationDatasource(c.Request.Context(), applicationID, datasourceID)
	if err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to get application datasource: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "failed to get application datasource",
		})

		return
	}

	c.JSON(http.StatusOK, resp)
}

// DisconnectDatasourcesFromApplication godoc
//
//	@Summary		Disconnect a datasource from an application
//	@Description	Removes a single datasource connector from each eligible service in a running application and deletes the service_dependency record.
//	@Tags			Datasources
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id				path	string	true	"Application ID (UUID)"
//	@Param			datasource_id	path	string	true	"Datasource ID (UUID)"
//	@Success		204				"Datasource disconnected successfully"
//	@Failure		400				{object}	ErrorResponse	"Invalid application or datasource ID"
//	@Failure		401				{object}	ErrorResponse	"Unauthorized"
//	@Failure		403				{object}	ErrorResponse	"User doesn't own this application"
//	@Failure		404				{object}	ErrorResponse	"Datasource not connected to this application"
//	@Failure		502				{object}	ErrorResponse	"Downstream Digitize service returned an error"
//	@Failure		500				{object}	ErrorResponse	"Internal Server Error"
//	@Router			/applications/{id}/datasources/{datasource_id} [delete]
func (h *DatasourceHandler) DisconnectDatasourcesFromApplication(c *gin.Context) {
	applicationID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid application ID: %v", err),
		})

		return
	}

	datasourceID, err := uuid.Parse(c.Param("datasource_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("Invalid datasource ID: %v", err),
		})

		return
	}

	// Extract authenticated user from context.
	userID := c.GetString(middleware.CtxUserIDKey)

	if err := h.datasourceSvc.DisconnectDatasourcesFromApplication(c.Request.Context(), applicationID, userID, datasourceID); err != nil {
		if valErr, ok := err.(*repository.ValidationError); ok {
			c.JSON(valErr.Code, ErrorResponse{Error: valErr.Message})

			return
		}

		logger.ErrorfCtx(c.Request.Context(), "failed to disconnect datasource from application: %v", err)
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error: "Failed to disconnect datasource from application",
		})

		return
	}

	c.Status(http.StatusNoContent)
}

// Made with Bob
