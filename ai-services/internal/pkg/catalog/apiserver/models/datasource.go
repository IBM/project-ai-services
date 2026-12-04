package models

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
)

// CreateDatasourceRequest is the request body for creating a new datasource connector.
type CreateDatasourceRequest struct {
	// Name is the unique human-readable label for this connector.
	// Must be 3–100 characters; only letters, digits, hyphens (-), and underscores (_) are
	// allowed. Duplicate-name detection is case-insensitive ("My-DB" and "my-db" conflict).
	Name string `json:"name" binding:"required,min=3,max=100"`
	// ProviderID identifies the provider implementation (e.g. "object_storage", "file_system").
	ProviderID string `json:"provider_id" binding:"required"`
	// Params holds the provider-specific configuration. Sensitive fields (format: "password"
	// in the JSON schema) are encrypted at rest; all other fields are stored in plain text.
	Params map[string]any `json:"params" binding:"required"`
	// CreatedBy is set from the auth context, never from the request body.
	CreatedBy string `json:"-"`
}

// CreateDatasourceResponse is the response body returned after a successful datasource creation.
type CreateDatasourceResponse struct {
	ID string `json:"id"`
}

// UpdateDatasourceRequest is the request body for updating datasource credentials.
// Only the credential fields for the provider may be updated; structural fields are
// immutable after creation. Any non-updatable field present in Params is silently ignored.
type UpdateDatasourceRequest struct {
	// Params holds the credential fields to update. Only fields in the provider's
	// schema whose ui:section is "Authentication" may be changed; structural fields
	// are filtered out server-side.
	// Note: binding:"required" only prevents null/missing — an empty map is rejected in the
	// service layer, which also validates that at least one updatable field is present.
	Params map[string]any `json:"params" binding:"required"`
}

// PropagationError describes a single Digitize propagation failure during a datasource update.
type PropagationError struct {
	// ID is the UUID of the application whose Digitize service could not be updated.
	ID string `json:"id"`
	// Name is the display name of that application, for UI rendering.
	Name string `json:"name"`
	// Error is the human-readable reason the propagation failed.
	Error string `json:"error"`
}

// DatasourceItem is the public representation of a datasource connector returned by the API.
// Sensitive credential fields are never included.
type DatasourceItem struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Provider  string    `json:"provider"`
	Status    string    `json:"status"`
	Message   string    `json:"message,omitempty"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// UpdateDatasourceResponse is the response body returned after a successful datasource update.
// When all Digitize propagations succeed, PropagationErrors is nil (omitted from JSON).
// When one or more propagations fail, the array is populated but the overall HTTP status is
// still 200 OK — the record was saved; only downstream propagation is partial.
type UpdateDatasourceResponse struct {
	DatasourceItem
	// PropagationErrors lists any downstream Digitize propagation failures.
	// Omitted when all propagations succeeded.
	PropagationErrors []PropagationError `json:"propagation_errors,omitempty"`
}

// DatasourceProviderInfo is the provider sub-object embedded in datasource API responses.
// The name is resolved at query time via catalog.CatalogProvider.LoadConnector; the id is
// stored in the DB connectors.provider column.
type DatasourceProviderInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// excludedServiceDetailKeys are the downstream connector fields that are not copied into
// service_details: id, status and message are already returned as typed fields, name and type
// are already known from the catalog's own record, and connection_details is never forwarded.
var excludedServiceDetailKeys = []string{"id", "name", "type", "connection_details", "status", "message"}

// serviceSpecificFields returns every field of a downstream connector JSON object that is not
// listed in excludedServiceDetailKeys, untouched. For example last_sync_at and total_files for
// Digitize, or last_trained_at and table for Forecast.
func serviceSpecificFields(data []byte) (map[string]any, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	for _, key := range excludedServiceDetailKeys {
		delete(raw, key)
	}

	return raw, nil
}

// ConnectorSyncState holds the fields returned by the downstream service pod's
// GET /v1/connectors/{id} endpoint.
type ConnectorSyncState struct {
	SyncStatus string `json:"status"`
	Message    string `json:"message,omitempty"`
	// ServiceDetails holds all other fields returned by the service, as-is.
	ServiceDetails map[string]any `json:"-"`
}

// UnmarshalJSON decodes the typed fields and captures the remaining service-specific fields.
func (s *ConnectorSyncState) UnmarshalJSON(data []byte) error {
	type plain ConnectorSyncState

	if err := json.Unmarshal(data, (*plain)(s)); err != nil {
		return err
	}

	details, err := serviceSpecificFields(data)
	if err != nil {
		return err
	}

	s.ServiceDetails = details

	return nil
}

// ServiceSyncDetails holds the live sync state fetched from the connected service for a
// single linked service. Fields map directly to what the downstream connector API returns.
// ErrMsg is populated when the sync state could not be fetched; omitted on success.
// This matches the err_msg pattern used in ConnectedApplicationItem.
type ServiceSyncDetails struct {
	// SyncStatus is the current sync state from the service. Set to "unknown" when unreachable.
	SyncStatus string `json:"status"`
	// Message contains the current status and phase description from the connector
	// (e.g. "x new files found", "Processing x/y files", or error details).
	// Omitted when empty.
	Message string `json:"message,omitempty"`
	// ServiceDetails holds the service-specific fields returned by the service, forwarded as-is
	// (e.g. last_sync_at and total_files for Digitize; last_trained_at and table for Forecast).
	ServiceDetails map[string]any `json:"service_details,omitempty"`
	// ErrMsg is populated when the connected service was unreachable or returned an error.
	// Omitted from the JSON response when empty (i.e. when the service was reachable).
	ErrMsg string `json:"err_msg,omitempty"`
}

// GetApplicationDatasourceResponse is the response body for
// GET /api/v1/applications/:id/datasources/:datasource_id.
// Catalog identity fields (id, name, status, provider) are sourced from the connectors
// table; live sync fields are nested under sync_details and sourced from the linked service.
// The service-specific fields are in sync_details.service_details. When the service is
// unreachable, sync_details degrades gracefully: status = "unknown", err_msg populated and no
// service-specific fields are returned.
type GetApplicationDatasourceResponse struct {
	// ID is the UUID of the datasource connector.
	ID string `json:"id"`
	// Name is the unique human-readable label for this connector.
	Name string `json:"name"`
	// Status is the catalog-side connectivity health: "connected" or "offline".
	Status string `json:"status"`
	// Message contains a human-readable description of the current status (omitted when empty).
	Message string `json:"message,omitempty"`
	// Provider contains the provider ID and its resolved display name.
	Provider DatasourceProviderInfo `json:"provider"`
	// SyncDetails contains live sync state fetched from the linked service.
	SyncDetails ServiceSyncDetails `json:"sync_details"`
}

// ConnectorItem is one entry returned by GET /v1/connectors on the service pod.
// It is the connector's ID plus the sync state shared with GET /v1/connectors/{id}.
type ConnectorItem struct {
	ID string `json:"id"`
	ConnectorSyncState
}

// UnmarshalJSON decodes the connector ID and delegates the sync state (including the
// service-specific fields) to ConnectorSyncState.
func (c *ConnectorItem) UnmarshalJSON(data []byte) error {
	var idOnly struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal(data, &idOnly); err != nil {
		return err
	}

	c.ID = idOnly.ID

	return c.ConnectorSyncState.UnmarshalJSON(data)
}

// ConnectedApplicationItem is one entry in the applications array of GetDatasourceResponse and
// DatasourceApplicationsResponse. Identity fields are sourced from the
// service_dependencies → services → applications DB join; sync fields are fetched live
// from the downstream service pod and gracefully degrade to "unknown" when unreachable.
type ConnectedApplicationItem struct {
	// ID is the UUID of the application that owns this service.
	ID string `json:"id"`
	// Name is the human-readable display name of the owning application.
	Name string `json:"name"`
	// CatalogID is the catalog identifier of the owning application (e.g. "rag").
	CatalogID string `json:"catalog_id"`
	// Type is the resolved catalog type name of the owning application (e.g. "Digital Assistants").
	// Falls back to CatalogID when the catalog entry cannot be loaded.
	Type string `json:"type"`
	// SyncStatus is the current sync state sourced from the downstream service pod.
	// Set to "unknown" when the pod is unreachable.
	SyncStatus string `json:"sync_status"`
	// ServiceDetails holds the service-specific fields returned by the downstream service pod,
	// forwarded as-is (e.g. last_sync_at for Digitize; last_trained_at for Forecast).
	ServiceDetails map[string]any `json:"service_details,omitempty"`
	// ErrMsg is populated when sync state could not be fetched (e.g. service unreachable or
	// no endpoint registered). Empty on success.
	ErrMsg string `json:"err_msg,omitempty"`
}

// GetDatasourceResponse is the response body for GET /api/v1/datasources/:id.
// It returns the full connector record with non-sensitive metadata and the list of
// connected applications enriched with live sync state from each downstream service pod.
type GetDatasourceResponse struct {
	// ID is the UUID of the datasource connector.
	ID string `json:"id"`
	// Name is the unique human-readable label.
	Name string `json:"name"`
	// Type is always "datasource".
	Type string `json:"type"`
	// Provider contains the provider ID and its resolved display name.
	Provider DatasourceProviderInfo `json:"provider"`
	// Status is the current connectivity status ("connected" or "offline").
	Status string `json:"status"`
	// Message contains a human-readable description of the current status (may be empty).
	Message string `json:"message,omitempty"`
	// Metadata holds the non-sensitive configuration fields.
	// Sensitive fields (e.g. secret_access_key, private_key) are always stripped.
	Metadata map[string]any `json:"metadata"`
	// Applications lists every application currently connected to this datasource,
	// enriched with live sync state from each downstream service pod.
	Applications []ConnectedApplicationItem `json:"applications"`
	// CreatedAt is the creation timestamp.
	CreatedAt time.Time `json:"created_at"`
	// UpdatedAt is the last-update timestamp.
	UpdatedAt time.Time `json:"updated_at"`
}

// DatasourceResponse is the API response for a single datasource connector.
// Sensitive credential fields are never included.
type DatasourceResponse struct {
	ID                string                 `json:"id"`
	Name              string                 `json:"name"`
	Type              string                 `json:"type"`
	Provider          DatasourceProviderInfo `json:"provider"`
	Status            string                 `json:"status"`
	Message           string                 `json:"message,omitempty"`
	ConnectedServices int                    `json:"connected_services"`
	CreatedAt         string                 `json:"created_at"`
	UpdatedAt         string                 `json:"updated_at"`
}

// DatasourceListResponse is the paginated response for the list datasources endpoint.
// Pagination reuses types.PaginationMetadata — the single canonical pagination type.
type DatasourceListResponse struct {
	Data       []DatasourceResponse     `json:"data"`
	Pagination types.PaginationMetadata `json:"pagination"`
}

// ListDatasourcesRequest carries validated pagination and filter params for the list endpoint.
type ListDatasourcesRequest struct {
	Page        int
	PageSize    int
	Status      string
	Provider    string
	ServiceType string // Optional: filter datasources compatible with a service catalog ID
	Search      string // Optional: case-insensitive substring search on datasource name
}

// ApplicationDatasourceItem is one entry in the GET /api/v1/applications/:id/datasources list.
type ApplicationDatasourceItem struct {
	// ID is the UUID of the datasource connector.
	ID string `json:"id"`
	// Name is the human-readable label of the datasource.
	Name string `json:"name"`
	// Provider contains the provider ID and its resolved display name.
	Provider DatasourceProviderInfo `json:"provider"`
	// Status is the connector's sync_status sourced live from the service pod.
	// Set to "unknown" when the service pod is unreachable.
	Status string `json:"status"`
	// ServiceDetails holds the service-specific fields returned by the service pod, forwarded
	// as-is (e.g. last_sync_at and total_files for Digitize; last_trained_at and table for
	// Forecast).
	ServiceDetails map[string]any `json:"service_details,omitempty"`
	// Message is sourced directly from the connector's message field on the service pod.
	// It covers all phases: "x new files found", "Processing x/y files", and error details.
	// Empty when no sync has run yet or the service pod is unreachable.
	Message string `json:"message,omitempty"`
	// ErrMsg is populated when sync state could not be fetched (e.g. service unreachable or
	// no endpoint registered). Empty on success.
	ErrMsg string `json:"err_msg,omitempty"`
}

// ApplicationDatasourceListResponse is the paginated response for
// GET /api/v1/applications/:id/datasources.
type ApplicationDatasourceListResponse struct {
	Data       []ApplicationDatasourceItem `json:"data"`
	Pagination types.PaginationMetadata    `json:"pagination"`
}

// ListApplicationDatasourcesRequest carries validated pagination and filter params for the
// application-scoped datasource list endpoint.
type ListApplicationDatasourcesRequest struct {
	ApplicationID string
	Page          int
	PageSize      int
	Search        string // Optional: case-insensitive substring search on datasource name
}

// ServiceParams holds deploy-time service params keyed by service catalog ID.
type ServiceParams map[string]map[string]any

// ConnectDatasourceRequest is the payload sent to the downstream service pod.
type ConnectDatasourceRequest struct {
	ID                string         `json:"id"`
	Name              string         `json:"name"`
	Type              string         `json:"type"`
	AllowedExtensions []string       `json:"allowed_extensions,omitempty"`
	ConnectionDetails map[string]any `json:"connection_details"`
	// ServiceSettings carries the service's deploy-time params. It is only populated for services
	// whose datasource.include_service_settings is true.
	ServiceSettings map[string]any `json:"service_settings,omitempty"`
}

// ConnectDatasourcesRequest is the request body for connecting one or more datasources to an application.
type ConnectDatasourcesRequest struct {
	// DatasourceIDs is the list of datasource connector UUIDs to connect.
	DatasourceIDs []string `json:"datasource_ids" binding:"required,min=1"`
}

// DatasourceConnectionError is a per-datasource error entry in a ConnectDatasourcesResponse.
type DatasourceConnectionError struct {
	DatasourceID string `json:"datasource_id"`
	Error        string `json:"error"`
}

// ConnectDatasourcesResponse is returned when one or more datasources fail to connect.
// On full success the handler returns 204 No Content with no body.
type ConnectDatasourcesResponse struct {
	Errors []DatasourceConnectionError `json:"errors"`
}

// DatasourceApplicationsResponse is the response body for GET /api/v1/datasources/:id/applications.
// It returns the list of applications currently connected to the datasource, enriched with live
// sync state from each downstream service pod. The applications array reuses ConnectedApplicationItem
// verbatim — identical shape to the applications field in GetDatasourceResponse.
type DatasourceApplicationsResponse struct {
	// DatasourceID is the UUID of the queried datasource connector.
	DatasourceID string `json:"datasource_id"`
	// Applications lists every application currently connected to this datasource,
	// enriched with live sync state from each downstream service pod.
	Applications []ConnectedApplicationItem `json:"applications"`
}

// DatasourceDataRequest holds the query parameters of GET /api/v1/datasources/:id/data.
type DatasourceDataRequest struct {
	// Type is the data/metadata type discriminator (e.g. tables, columns).
	Type string `form:"type"`
	// Table is the target table name; required when Type is columns.
	Table string `form:"table"`
	// CreatedBy is set from the auth context, never from the request. The datasource must be owned by this user.
	CreatedBy string `form:"-"`
}

// DatasourceDataResponse is the unified response envelope for GET /api/v1/datasources/:id/data.
type DatasourceDataResponse struct {
	DatasourceID uuid.UUID      `json:"datasource_id"`
	Provider     string         `json:"provider"`
	Type         string         `json:"type"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	Data         any            `json:"data"`
}

// Made with Bob
