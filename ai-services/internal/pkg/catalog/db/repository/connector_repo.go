package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
)

// ErrConnectorInUse is returned by DeleteIfUnlinked when the connector is still
// referenced by one or more service_dependencies rows.
var ErrConnectorInUse = errors.New("connector is in use")

// ErrConnectorNotFound is returned when a connector cannot be located by its ID.
var ErrConnectorNotFound = errors.New("connector not found")

// connectorStatusPriority ranks connectors for listing: offline first, then connected.
var connectorStatusPriority = buildStatusPriorityCase("status",
	[]string{string(models.ConnectorStatusOffline)},
	[]string{string(models.ConnectorStatusConnected)},
)

// ConnectorFilters defines optional filters and pagination parameters for List queries.
// All fields are optional at the repository level; omitted fields are not included in the
// WHERE clause. Callers that scope queries to a specific type (e.g. ListDatasources, which
// always sets Type = "datasource") are responsible for populating the relevant fields.
type ConnectorFilters struct {
	Type      string                 // Optional: filter by connector type (e.g. "datasource")
	Status    models.ConnectorStatus // Optional: filter by connector status
	Providers []string               // Optional: filter by provider identifiers (e.g. "object_storage", "file_system")
	Search    string                 // Optional: case-insensitive substring search on connector name
	Limit     int                    // Optional: maximum number of records to return
	Offset    int                    // Optional: number of records to skip
}

// ConnectorUpdateFields holds the fields that may be changed after creation.
// Name, type, and provider are immutable; metadata, status, and message are mutable.
type ConnectorUpdateFields struct {
	Metadata map[string]any
	Status   models.ConnectorStatus
	Message  string
}

// ModelConnectorDetails contains the API-safe fields needed to identify a model connector.
// ComponentType is projected from metadata separately so credentials are never loaded.
type ModelConnectorDetails struct {
	ID            uuid.UUID
	Name          string
	Type          string
	Provider      string
	ComponentType string
	Status        models.ConnectorStatus
	Message       string
}

// ConnectorRepository defines the interface for connector data operations.
type ConnectorRepository interface {
	// Insert creates a new connector, populating the ID, CreatedAt, and UpdatedAt fields on success.
	Insert(ctx context.Context, connector *models.Connector) error
	// GetByName retrieves a connector by its unique name.
	// Returns nil (not an error) when no connector with that name exists.
	GetByName(ctx context.Context, name string) (*models.Connector, error)
	// GetByID retrieves a connector by its UUID.
	// When includeCreds is false the metadata column is omitted (safe for API responses).
	// When includeCreds is true the full row including metadata is returned; callers are
	// responsible for decrypting sensitive fields in-memory and must never forward the
	// raw value to any API response.
	// Returns ErrConnectorNotFound if the row does not exist.
	GetByID(ctx context.Context, id uuid.UUID, includeCreds bool) (*models.Connector, error)
	// GetByIDs fetches multiple connectors by their UUIDs in a single query and returns them
	// as a map keyed by connector ID. Connectors not found in the DB are simply absent from
	// the map. Sensitive metadata is never included.
	GetByIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error)
	// GetModelConnectorsByIDs fetches API-safe model connector details by ID, including
	// component_type from metadata without selecting credentials.
	GetModelConnectorsByIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]ModelConnectorDetails, error)
	// List returns a page of connectors matching the optional filters.
	// Sensitive metadata is never included in the returned structs.
	List(ctx context.Context, filters *ConnectorFilters) ([]models.Connector, error)
	// GetCount returns the total count of connectors matching the filters.
	GetCount(ctx context.Context, filters *ConnectorFilters) (int, error)
	// Update applies a partial update of credential metadata fields only.
	// Name, type, and provider are immutable after creation.
	Update(ctx context.Context, id uuid.UUID, fields ConnectorUpdateFields) (*models.Connector, error)
	// DeleteIfUnlinked removes a connector from the database inside a serializable transaction.
	// It checks for existence and absence of service_dependencies atomically:
	//   - Returns ErrConnectorNotFound if the connector does not exist.
	//   - Returns ErrConnectorInUse (with the linked count in the error message) if
	//     one or more service_dependencies rows reference the connector.
	//   - Returns nil on successful deletion.
	DeleteIfUnlinked(ctx context.Context, id uuid.UUID, depType models.DependencyType) (int, error)
	// UpdateStatus sets the status and message columns for the given connector.
	// Used by the ConnectorSyncJob heartbeat.
	UpdateStatus(ctx context.Context, id uuid.UUID, status models.ConnectorStatus, message string) error
}

// connectorRepo implements ConnectorRepository using pgx.
type connectorRepo struct {
	pool *pgxpool.Pool
}

// NewConnectorRepository creates a new ConnectorRepository backed by the provided connection pool.
func NewConnectorRepository(pool *pgxpool.Pool) ConnectorRepository {
	return &connectorRepo{pool: pool}
}

// nonSensitiveColumns is the SELECT projection for API-safe queries.
const nonSensitiveColumns = "id, name, type, provider, status, message, created_by, created_at, updated_at"

// allColumns extends nonSensitiveColumns with credential columns for internal-use queries
// (sync job, Digitize propagation). Never use this on any response path.
const allColumns = nonSensitiveColumns + ", metadata"

// scanConnector scans a pgx.Rows row projected from nonSensitiveColumns into a Connector.
func scanConnector(rows pgx.Rows) (*models.Connector, error) {
	c := &models.Connector{}
	var message sql.NullString

	if err := rows.Scan(
		&c.ID, &c.Name, &c.Type, &c.Provider, &c.Status,
		&message, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("failed to scan connector: %w", err)
	}

	if message.Valid {
		c.Message = message.String
	}

	return c, nil
}

// scanConnectorWithCreds scans a pgx.Rows row projected from allColumns into a Connector,
// populating the Metadata field. Must only be used on internal (non-response) paths.
func scanConnectorWithCreds(rows pgx.Rows) (*models.Connector, error) {
	c := &models.Connector{}
	var message sql.NullString
	var metadataJSON []byte

	// Column order must match allColumns: public cols first, then metadata.
	if err := rows.Scan(
		&c.ID, &c.Name, &c.Type, &c.Provider, &c.Status,
		&message, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt, &metadataJSON,
	); err != nil {
		return nil, fmt.Errorf("failed to scan connector: %w", err)
	}

	if message.Valid {
		c.Message = message.String
	}

	if len(metadataJSON) > 0 {
		if err := json.Unmarshal(metadataJSON, &c.Metadata); err != nil {
			return nil, fmt.Errorf("failed to unmarshal connector metadata: %w", err)
		}
	}

	return c, nil
}

// Insert creates a new connector row, populating the ID, CreatedAt, and UpdatedAt fields on success.
// Sensitive fields inside connector.Metadata are stored as-is for now.
func (r *connectorRepo) Insert(ctx context.Context, connector *models.Connector) error {
	if connector.ID == uuid.Nil {
		connector.ID = uuid.New()
	}

	metadataJSON, err := json.Marshal(connector.Metadata)
	if err != nil {
		return fmt.Errorf("failed to marshal connector metadata: %w", err)
	}

	query := `
		INSERT INTO connectors (id, name, type, provider, status, message, metadata, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING created_at, updated_at
	`

	err = r.pool.QueryRow(
		ctx, query,
		connector.ID,
		connector.Name,
		connector.Type,
		connector.Provider,
		connector.Status,
		sql.NullString{String: connector.Message, Valid: connector.Message != ""},
		metadataJSON,
		connector.CreatedBy,
	).Scan(&connector.CreatedAt, &connector.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to insert connector: %w", err)
	}

	return nil
}

// GetByName retrieves a connector by its unique name.
// The comparison is case-insensitive so that "My-DB" and "my-db" are treated as the same name.
// Returns nil (not an error) when no connector with that name exists.
func (r *connectorRepo) GetByName(ctx context.Context, name string) (*models.Connector, error) {
	query := `SELECT ` + nonSensitiveColumns + ` FROM connectors WHERE LOWER(name) = LOWER($1)`

	rows, err := r.pool.Query(ctx, query, name)
	if err != nil {
		return nil, fmt.Errorf("failed to get connector by name: %w", err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("failed to get connector by name: %w", err)
		}

		return nil, nil
	}

	return scanConnector(rows)
}

// GetByID retrieves a connector by UUID.
// Pass includeCreds=false for API responses (metadata omitted).
// Pass includeCreds=true for internal paths that need credentials (sync job, Digitize propagation);
// the caller must decrypt sensitive fields in-memory and must never forward the value to a response.
func (r *connectorRepo) GetByID(ctx context.Context, id uuid.UUID, includeCreds bool) (*models.Connector, error) {
	var colList string
	if includeCreds {
		colList = allColumns
	} else {
		colList = nonSensitiveColumns
	}

	query := `SELECT ` + colList + ` FROM connectors WHERE id = $1`

	rows, err := r.pool.Query(ctx, query, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get connector: %w", err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("failed to get connector: %w", err)
		}

		return nil, ErrConnectorNotFound
	}

	if includeCreds {
		return scanConnectorWithCreds(rows)
	}

	return scanConnector(rows)
}

// GetByIDs fetches all connectors whose IDs are in ids in a single query.
// Returns a map keyed by connector ID; IDs absent from the DB are simply not present.
// Sensitive metadata is never selected.
func (r *connectorRepo) GetByIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]models.Connector, error) {
	if len(ids) == 0 {
		return make(map[uuid.UUID]models.Connector), nil
	}

	query := `SELECT ` + nonSensitiveColumns + ` FROM connectors WHERE id = ANY($1)`

	rows, err := r.pool.Query(ctx, query, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to get connectors by IDs: %w", err)
	}
	defer rows.Close()

	result := make(map[uuid.UUID]models.Connector, len(ids))

	for rows.Next() {
		c, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}

		result[c.ID] = *c
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating connectors by IDs: %w", err)
	}

	return result, nil
}

// GetModelConnectorsByIDs returns only model connectors and projects just their
// component_type from metadata; credential fields are never selected.
func (r *connectorRepo) GetModelConnectorsByIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]ModelConnectorDetails, error) {
	if len(ids) == 0 {
		return make(map[uuid.UUID]ModelConnectorDetails), nil
	}

	query := `
		SELECT id, name, type, provider,
		       COALESCE(metadata->>'component_type', ''),
		       status::text, message
		FROM connectors
		WHERE id = ANY($1) AND type = $2
	`

	rows, err := r.pool.Query(ctx, query, ids, constants.ConnectorTypeModels)
	if err != nil {
		return nil, fmt.Errorf("failed to get model connectors by IDs: %w", err)
	}
	defer rows.Close()

	result := make(map[uuid.UUID]ModelConnectorDetails, len(ids))
	for rows.Next() {
		var connector ModelConnectorDetails
		var message sql.NullString
		if err := rows.Scan(
			&connector.ID,
			&connector.Name,
			&connector.Type,
			&connector.Provider,
			&connector.ComponentType,
			&connector.Status,
			&message,
		); err != nil {
			return nil, fmt.Errorf("failed to scan model connector: %w", err)
		}
		if message.Valid {
			connector.Message = message.String
		}

		result[connector.ID] = connector
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating model connectors: %w", err)
	}

	return result, nil
}

// connectorSearchColumns defines the columns searched when a ?q= term is provided.
var connectorSearchColumns = []string{"name"}

// buildWhereClause constructs the WHERE clause string and positional arguments from the
// provided filters.
func buildWhereClause(filters *ConnectorFilters) (string, []interface{}) {
	args := []interface{}{}
	whereClauses := []string{}

	if filters != nil {
		if filters.Type != "" {
			whereClauses = append(whereClauses, fmt.Sprintf("type = $%d", len(args)+1))
			args = append(args, filters.Type)
		}
		if filters.Status != "" {
			whereClauses = append(whereClauses, fmt.Sprintf("status = $%d", len(args)+1))
			args = append(args, filters.Status)
		}
		if len(filters.Providers) > 0 {
			whereClauses = append(whereClauses, fmt.Sprintf("provider = ANY($%d)", len(args)+1))
			args = append(args, filters.Providers)
		}
		if filters.Search != "" {
			whereClauses = append(whereClauses, buildSearchClause(connectorSearchColumns, &args, filters.Search))
		}
	}

	where := ""
	if len(whereClauses) > 0 {
		where = " WHERE " + strings.Join(whereClauses, " AND ")
	}

	return where, args
}

// GetCount returns the total count of connectors matching the filters.
func (r *connectorRepo) GetCount(ctx context.Context, filters *ConnectorFilters) (int, error) {
	where, args := buildWhereClause(filters)

	var total int
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM connectors`+where, args...).Scan(&total); err != nil {
		return 0, fmt.Errorf("failed to count connectors: %w", err)
	}

	return total, nil
}

// buildListQuery constructs the SELECT query and arguments for List.
func (r *connectorRepo) buildListQuery(filters *ConnectorFilters) (string, []interface{}) {
	where, args := buildWhereClause(filters)

	query := `SELECT ` + nonSensitiveColumns + ` FROM connectors` + where +
		` ORDER BY ` + connectorStatusPriority + `, created_at DESC`

	if filters != nil {
		if filters.Limit > 0 {
			query += fmt.Sprintf(" LIMIT $%d", len(args)+1)
			args = append(args, filters.Limit)
		}
		if filters.Offset > 0 {
			query += fmt.Sprintf(" OFFSET $%d", len(args)+1)
			args = append(args, filters.Offset)
		}
	}

	return query, args
}

// List returns a page of connectors matching optional filters.
// Sensitive metadata is not selected.
func (r *connectorRepo) List(ctx context.Context, filters *ConnectorFilters) ([]models.Connector, error) {
	listQuery, args := r.buildListQuery(filters)

	rows, err := r.pool.Query(ctx, listQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list connectors: %w", err)
	}
	defer rows.Close()

	var connectors []models.Connector
	for rows.Next() {
		c, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}
		connectors = append(connectors, *c)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating connectors: %w", err)
	}

	return connectors, nil
}

// Update replaces the metadata JSONB column for the given connector.
// Name, type, and provider are immutable and are never touched here.
// Sensitive fields inside fields.Metadata are stored as-is for now.
func (r *connectorRepo) Update(ctx context.Context, id uuid.UUID, fields ConnectorUpdateFields) (*models.Connector, error) {
	metadataJSON, err := json.Marshal(fields.Metadata)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal connector metadata: %w", err)
	}

	query := `
		UPDATE connectors
		SET metadata = $1, status = $2, message = $3, updated_at = NOW()
		WHERE id = $4
		RETURNING ` + nonSensitiveColumns

	rows, err := r.pool.Query(ctx, query, metadataJSON, fields.Status, sql.NullString{String: fields.Message, Valid: fields.Message != ""}, id)
	if err != nil {
		return nil, fmt.Errorf("failed to update connector: %w", err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("failed to update connector: %w", err)
		}

		return nil, ErrConnectorNotFound
	}

	return scanConnector(rows)
}

// DeleteIfUnlinked removes a connector atomically inside a serializable transaction.
// All three phases run in the same transaction to prevent a concurrent link operation
// from slipping between the guard and the DELETE:
//
//  1. Verify the connector exists — returns ErrConnectorNotFound if not.
//  2. Count service_dependencies rows — returns ErrConnectorInUse if > 0.
//  3. DELETE the connector row.
//
// Returns (linkedCount, nil) on success (linkedCount is always 0 at that point)
// and (linkedCount, ErrConnectorInUse) when blocked.
func (r *connectorRepo) DeleteIfUnlinked(ctx context.Context, id uuid.UUID, depType models.DependencyType) (int, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Phase 1: verify the connector exists.
	var exists bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM connectors WHERE id = $1)`, id,
	).Scan(&exists); err != nil {
		return 0, fmt.Errorf("failed to check connector existence: %w", err)
	}

	if !exists {
		return 0, ErrConnectorNotFound
	}

	// Phase 2: count service_dependencies rows that reference this connector.
	var linkedCount int
	if err := tx.QueryRow(ctx,
		`SELECT COUNT(*) FROM service_dependencies WHERE dependency_id = $1 AND dependency_type = $2`,
		id, depType,
	).Scan(&linkedCount); err != nil {
		return 0, fmt.Errorf("failed to count connector dependencies: %w", err)
	}

	if linkedCount > 0 {
		return linkedCount, ErrConnectorInUse
	}

	// Phase 3: delete the connector row.
	if _, err := tx.Exec(ctx, `DELETE FROM connectors WHERE id = $1`, id); err != nil {
		return 0, fmt.Errorf("failed to delete connector: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("failed to commit delete transaction: %w", err)
	}

	return 0, nil
}

// UpdateStatus sets the status and message columns for the given connector.
// Used by the ConnectorSyncJob to record the outcome of each heartbeat cycle.
func (r *connectorRepo) UpdateStatus(ctx context.Context, id uuid.UUID, status models.ConnectorStatus, message string) error {
	query := `
		UPDATE connectors
		SET status = $1, message = $2, updated_at = NOW()
		WHERE id = $3
	`

	_, err := r.pool.Exec(ctx, query, status, sql.NullString{String: message, Valid: message != ""}, id)
	if err != nil {
		return fmt.Errorf("failed to update connector status: %w", err)
	}

	return nil
}
