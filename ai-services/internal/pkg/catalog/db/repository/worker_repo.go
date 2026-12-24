package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
)

// WorkerUpdate carries the fields that may be changed by Update.
// Nil fields are left unchanged.
type WorkerUpdate struct {
	Status        *models.WorkerStatus
	LastHeartbeat *time.Time
	Message       *string
}

// workerStatusPriority ranks workers for listing: disconnected first, then pending, then ready.
var workerStatusPriority = buildStatusPriorityCase("status",
	[]string{string(models.WorkerStatusDisconnected)},
	[]string{string(models.WorkerStatusPending)},
	[]string{string(models.WorkerStatusReady)},
)

// workerSearchColumns defines the columns searched when a ?q= term is provided.
// Add column names here to extend search to additional fields in future.
var workerSearchColumns = []string{"name"}

// ListWorkersRequest carries the parameters for listing workers.
type ListWorkersRequest struct {
	Search string // Optional: case-insensitive substring search on the worker name
	Limit  int    // Optional: maximum number of records to return (for pagination)
	Offset int    // Optional: number of records to skip (for pagination)
}

// WorkerRepository defines the interface for worker data operations.
type WorkerRepository interface {
	// Upsert inserts a new worker or updates its runtime_type, status, and metadata on name conflict.
	Upsert(ctx context.Context, worker *models.Worker) error
	// Update applies a partial update to the fields set in WorkerUpdate; nil fields are left unchanged.
	Update(ctx context.Context, id uuid.UUID, update WorkerUpdate) error
	// Delete removes a worker by ID. Returns (false, nil) if no row matched.
	Delete(ctx context.Context, id uuid.UUID) (bool, error)
	// GetCount returns the total number of worker rows matching the request.
	GetCount(ctx context.Context, req *ListWorkersRequest) (int, error)
	// GetAll returns all worker rows matching the request, ordered by registered_at ascending.
	GetAll(ctx context.Context, req *ListWorkersRequest) ([]models.Worker, error)
	// GetByID returns the worker with the given UUID, or (nil, nil) if not found.
	GetByID(ctx context.Context, id uuid.UUID) (*models.Worker, error)
	// GetByName returns the worker with the given name, or (nil, nil) if not found.
	GetByName(ctx context.Context, name string) (*models.Worker, error)
	// GetApplicationIDsByWorkerIDs returns a map of worker UUID → list of application UUIDs
	// for every worker ID in the provided slice. If createdBy is non-empty, only applications
	// created by that user are returned; if empty, all applications on the workers are returned.
	// Workers with no applications are not included.
	GetApplicationIDsByWorkerIDs(ctx context.Context, workerIDs []uuid.UUID, createdBy string) (map[uuid.UUID][]uuid.UUID, error)
}

// workerRepo implements WorkerRepository using pgx.
type workerRepo struct {
	pool *pgxpool.Pool
}

// NewWorkerRepository creates a new WorkerRepository instance.
func NewWorkerRepository(pool *pgxpool.Pool) WorkerRepository {
	return &workerRepo{pool: pool}
}

// Upsert inserts a worker or, on name conflict, updates runtime_type, status,
// metadata, and timestamps. ID, RegisteredAt, and UpdatedAt are populated via RETURNING.
func (r *workerRepo) Upsert(ctx context.Context, worker *models.Worker) error {
	var metadataJSON []byte
	if worker.Metadata != nil {
		var err error
		metadataJSON, err = json.Marshal(worker.Metadata)
		if err != nil {
			return fmt.Errorf("failed to marshal worker metadata: %w", err)
		}
	}

	query := `
		INSERT INTO workers (name, runtime_type, status, message, metadata)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (name) DO UPDATE
			SET runtime_type   = EXCLUDED.runtime_type,
			    status         = EXCLUDED.status,
			    message        = EXCLUDED.message,
			    metadata       = EXCLUDED.metadata,
			    registered_at  = NOW(),
			    updated_at     = NOW()
		RETURNING id, registered_at, updated_at
	`

	err := r.pool.QueryRow(ctx, query,
		worker.Name,
		worker.RuntimeType,
		worker.Status,
		worker.Message,
		metadataJSON,
	).Scan(&worker.ID, &worker.RegisteredAt, &worker.UpdatedAt)
	if err != nil {
		return fmt.Errorf("failed to upsert worker: %w", err)
	}

	return nil
}

// Update performs a partial update on a worker row.
// Nil fields in WorkerUpdate are left unchanged via COALESCE. updated_at is always refreshed.
func (r *workerRepo) Update(ctx context.Context, id uuid.UUID, update WorkerUpdate) error {
	var hb sql.NullTime
	if update.LastHeartbeat != nil {
		hb = sql.NullTime{Time: *update.LastHeartbeat, Valid: true}
	}

	var statusArg any
	if update.Status != nil {
		statusArg = *update.Status
	}

	var messageArg sql.NullString
	if update.Message != nil {
		messageArg = sql.NullString{String: *update.Message, Valid: true}
	}

	query := `
		UPDATE workers
		SET status         = COALESCE($1, status),
		    last_heartbeat = COALESCE($2, last_heartbeat),
		    message        = COALESCE($3, message),
		    updated_at     = NOW()
		WHERE id = $4
	`

	_, err := r.pool.Exec(ctx, query, statusArg, hb, messageArg, id)
	if err != nil {
		return fmt.Errorf("failed to update worker %q: %w", id, err)
	}

	return nil
}

// Delete removes a worker by ID.
// Returns (true, nil) if the row was deleted, (false, nil) if no row matched.
func (r *workerRepo) Delete(ctx context.Context, id uuid.UUID) (bool, error) {
	query := `DELETE FROM workers WHERE id = $1`

	tag, err := r.pool.Exec(ctx, query, id)
	if err != nil {
		return false, fmt.Errorf("failed to delete worker %q: %w", id, err)
	}

	return tag.RowsAffected() > 0, nil
}

// buildWorkerWhereClauses builds the shared WHERE clauses and positional arguments for worker filter queries.
// It is used by both buildGetAllWorkerQuery and GetCount to guarantee consistent filtering.
func buildWorkerWhereClauses(req *ListWorkersRequest) ([]string, []interface{}) {
	args := []interface{}{}
	whereClauses := []string{}

	if req != nil && req.Search != "" {
		whereClauses = append(whereClauses, buildSearchClause(workerSearchColumns, &args, req.Search))
	}

	return whereClauses, args
}

// buildGetAllWorkerQuery constructs the SQL query and positional arguments for GetAll.
func buildGetAllWorkerQuery(req *ListWorkersRequest) (string, []interface{}) {
	whereClauses, args := buildWorkerWhereClauses(req)

	query := `SELECT id, name, runtime_type, status, message, last_heartbeat, metadata, registered_at, updated_at FROM workers`

	if len(whereClauses) > 0 {
		query += " WHERE " + strings.Join(whereClauses, " AND ")
	}

	query += " ORDER BY " + workerStatusPriority + ", registered_at ASC"

	if req != nil {
		if req.Limit > 0 {
			query += fmt.Sprintf(" LIMIT $%d", len(args)+1)
			args = append(args, req.Limit)
		}
		if req.Offset > 0 {
			query += fmt.Sprintf(" OFFSET $%d", len(args)+1)
			args = append(args, req.Offset)
		}
	}

	return query, args
}

// GetCount returns the total number of worker rows matching the request.
// Used for pagination metadata.
func (r *workerRepo) GetCount(ctx context.Context, req *ListWorkersRequest) (int, error) {
	query := `SELECT COUNT(*) FROM workers`
	whereClauses, args := buildWorkerWhereClauses(req)

	if len(whereClauses) > 0 {
		query += " WHERE " + strings.Join(whereClauses, " AND ")
	}

	var count int
	if err := r.pool.QueryRow(ctx, query, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count workers: %w", err)
	}

	return count, nil
}

// scanWorkerRow scans a single worker row into a Worker model.
func scanWorkerRow(rows pgx.Rows) (models.Worker, error) {
	var (
		w            models.Worker
		message      sql.NullString
		hb           sql.NullTime
		metadataJSON []byte
	)

	if err := rows.Scan(
		&w.ID, &w.Name, &w.RuntimeType, &w.Status,
		&message, &hb, &metadataJSON, &w.RegisteredAt, &w.UpdatedAt,
	); err != nil {
		return w, fmt.Errorf("failed to scan worker row: %w", err)
	}

	if message.Valid {
		w.Message = message.String
	}
	if hb.Valid {
		w.LastHeartbeat = &hb.Time
	}
	if len(metadataJSON) > 0 {
		if err := json.Unmarshal(metadataJSON, &w.Metadata); err != nil {
			return w, fmt.Errorf("failed to unmarshal worker metadata: %w", err)
		}
	}

	return w, nil
}

// GetAll returns all worker rows matching the request, ordered by registered_at ascending.
func (r *workerRepo) GetAll(ctx context.Context, req *ListWorkersRequest) ([]models.Worker, error) {
	query, args := buildGetAllWorkerQuery(req)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query workers: %w", err)
	}
	defer rows.Close()

	var workers []models.Worker

	for rows.Next() {
		w, err := scanWorkerRow(rows)
		if err != nil {
			return nil, err
		}

		workers = append(workers, w)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating worker rows: %w", err)
	}

	return workers, nil
}

// GetByID returns the worker with the given UUID, or (nil, nil) if not found.
func (r *workerRepo) GetByID(ctx context.Context, id uuid.UUID) (*models.Worker, error) {
	query := `
		SELECT id, name, runtime_type, status, message, last_heartbeat, metadata, registered_at, updated_at
		FROM workers
		WHERE id = $1
	`

	var (
		w            models.Worker
		message      sql.NullString
		hb           sql.NullTime
		metadataJSON []byte
	)

	err := r.pool.QueryRow(ctx, query, id).Scan(
		&w.ID, &w.Name, &w.RuntimeType, &w.Status,
		&message, &hb, &metadataJSON, &w.RegisteredAt, &w.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}

		return nil, fmt.Errorf("failed to get worker %q: %w", id, err)
	}

	if message.Valid {
		w.Message = message.String
	}
	if hb.Valid {
		w.LastHeartbeat = &hb.Time
	}

	if len(metadataJSON) > 0 {
		if err := json.Unmarshal(metadataJSON, &w.Metadata); err != nil {
			return nil, fmt.Errorf("failed to unmarshal worker metadata: %w", err)
		}
	}

	return &w, nil
}

// GetByName returns the worker with the given name, or (nil, nil) if not found.
// The match is case-insensitive so "Worker-A" and "worker-a" resolve to the
// same row regardless of how the name was stored.
func (r *workerRepo) GetByName(ctx context.Context, name string) (*models.Worker, error) {
	query := `
		SELECT id, name, runtime_type, status, message, last_heartbeat, metadata, registered_at, updated_at
		FROM workers
		WHERE LOWER(name) = LOWER($1)
	`

	var (
		w            models.Worker
		message      sql.NullString
		hb           sql.NullTime
		metadataJSON []byte
	)

	err := r.pool.QueryRow(ctx, query, name).Scan(
		&w.ID, &w.Name, &w.RuntimeType, &w.Status,
		&message, &hb, &metadataJSON, &w.RegisteredAt, &w.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}

		return nil, fmt.Errorf("failed to get worker %q: %w", name, err)
	}

	if message.Valid {
		w.Message = message.String
	}
	if hb.Valid {
		w.LastHeartbeat = &hb.Time
	}

	if len(metadataJSON) > 0 {
		if err := json.Unmarshal(metadataJSON, &w.Metadata); err != nil {
			return nil, fmt.Errorf("failed to unmarshal worker metadata: %w", err)
		}
	}

	return &w, nil
}

// GetApplicationIDsByWorkerIDs returns a map of worker UUID → []application UUID
// for all worker IDs in the given slice. A single query is used regardless of slice length.
// If createdBy is non-empty, only applications created by that user are returned.
// If createdBy is empty, all applications on the workers are returned.
// Workers with no applications are omitted from the result.
func (r *workerRepo) GetApplicationIDsByWorkerIDs(ctx context.Context, workerIDs []uuid.UUID, createdBy string) (map[uuid.UUID][]uuid.UUID, error) {
	if len(workerIDs) == 0 {
		return map[uuid.UUID][]uuid.UUID{}, nil
	}

	var (
		query string
		args  []any
	)

	if createdBy != "" {
		query = `
			SELECT worker_id, id
			FROM applications
			WHERE worker_id = ANY($1) AND created_by = $2
			ORDER BY worker_id, created_at ASC
		`
		args = []any{workerIDs, createdBy}
	} else {
		query = `
			SELECT worker_id, id
			FROM applications
			WHERE worker_id = ANY($1)
			ORDER BY worker_id, created_at ASC
		`
		args = []any{workerIDs}
	}

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query application IDs by worker IDs: %w", err)
	}
	defer rows.Close()

	result := make(map[uuid.UUID][]uuid.UUID)

	for rows.Next() {
		var workerID, appID uuid.UUID
		if err := rows.Scan(&workerID, &appID); err != nil {
			return nil, fmt.Errorf("failed to scan application row: %w", err)
		}

		result[workerID] = append(result[workerID], appID)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating application rows: %w", err)
	}

	return result, nil
}

// Made with Bob
