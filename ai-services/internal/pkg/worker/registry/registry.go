// Package registry manages the set of currently-connected workers.
// It holds only the in-process gRPC plumbing (command channel + result routing)
// that cannot live in the database. All durable worker state (status, metadata,
// heartbeat) is owned by the WorkerRepository.
package registry

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	workerpb "github.com/project-ai-services/ai-services/internal/pkg/worker/proto"
)

// ErrIngressHostInUse is returned by Register when another worker already holds the private
// ingress host the registering worker claims. Two workers with the same host would get the same
// certificate SAN, and TLS could not tell a misrouted request from a correct one.
var ErrIngressHostInUse = fmt.Errorf("private ingress host already in use by another worker")

// ErrReservedWorkerName is returned by Preregister for a name that is also the identity of a
// control-plane component. A worker certificate's CN is its name, and a worker's Caddy accepts the
// control plane by its CN, so a worker of this name would be accepted as the control plane.
var ErrReservedWorkerName = fmt.Errorf("worker name is reserved")

// ErrWorkerAlreadyActive is returned by Register when the named worker already
// has an active in-memory entry (i.e. a live CommandStream is open).
var ErrWorkerAlreadyActive = fmt.Errorf("worker already active")

// ErrWorkerAlreadyExists is returned by Preregister when the named worker is
// already registered and has completed registration (status is not pending).
var ErrWorkerAlreadyExists = fmt.Errorf("worker already exists")

// ErrWorkerNotFound is returned by Restore when the named worker has no DB row,
// or its status is pending (never completed bootstrap).
var ErrWorkerNotFound = fmt.Errorf("worker not found")

// ErrUnsupportedRuntimeType is returned by Register when runtimeType is not a
// recognised value (podman or openshift).
var ErrUnsupportedRuntimeType = fmt.Errorf("unsupported runtime_type")

// ErrWorkerHasApplications is returned by Deregister when the worker still has
// one or more applications assigned to it. The caller should surface this as a
// 409 Conflict so the operator knows they must delete those applications first.
var ErrWorkerHasApplications = fmt.Errorf("worker still has applications deployed on it")

// validRuntimeTypes is the list of runtime type strings accepted by Register.
var validRuntimeTypes = []models.WorkerRuntimeType{
	models.WorkerRuntimeTypePodman,
	models.WorkerRuntimeTypeOpenShift,
}

const (
	// commandChannelSize is the buffer size for the per-worker command channel.
	// Each concurrent deployment to the same worker writes one command to this
	// channel. A buffer large enough to hold all in-flight deployments prevents
	// HTTP handlers from blocking while the gRPC stream drains the queue.
	// 32 allows up to 32 simultaneous deployments targeting the same worker
	// without any back-pressure on the HTTP layer.
	commandChannelSize = 32
)

// WorkerEntry holds the in-process gRPC plumbing for a single connected worker.
// Durable fields (status, metadata, heartbeat) live in the DB, not here.
type WorkerEntry struct {
	// DBID is the UUID assigned by the database after the first Upsert.
	// It is zero-value until the first successful DB upsert.
	DBID uuid.UUID

	WorkerName  string
	RuntimeType string
	Metadata    map[string]string

	// CommandCh is written by RemoteRuntime to send commands to this worker.
	// The gateway goroutine reads from it and writes to the gRPC stream.
	CommandCh chan *workerpb.Command

	resultsMu sync.Mutex
	results   map[string]chan *workerpb.CommandResult
}

// waitForResult registers a result channel for commandID and returns it.
func (w *WorkerEntry) waitForResult(commandID string) chan *workerpb.CommandResult {
	ch := make(chan *workerpb.CommandResult, 1)
	w.resultsMu.Lock()
	w.results[commandID] = ch
	w.resultsMu.Unlock()

	return ch
}

// deliverResult routes an incoming result to the waiting caller.
func (w *WorkerEntry) deliverResult(res *workerpb.CommandResult) {
	id := res.GetCommandId()
	w.resultsMu.Lock()
	ch, ok := w.results[id]
	if ok {
		delete(w.results, id)
	}
	w.resultsMu.Unlock()
	if ok {
		select {
		case ch <- res:
		default:
		}
	}
}

// Registry tracks all currently-connected workers by name.
type Registry struct {
	mu         sync.RWMutex
	workers    map[string]*WorkerEntry
	repo       repository.WorkerRepository // may be nil in tests
	tokenStore *TokenStore

	// registerMu serialises Register so the check that a private ingress host is free and the
	// write that claims it are one step. Without it two workers registering at once could both
	// pass the check.
	registerMu sync.Mutex
}

// New creates a new Registry backed by the given WorkerRepository.
// Pass nil for tests that do not need DB persistence.
func New(repo repository.WorkerRepository) *Registry {
	return &Registry{
		workers:    make(map[string]*WorkerEntry),
		repo:       repo,
		tokenStore: NewTokenStore(),
	}
}

// Register upserts the worker into the DB (status=ready, with provided metadata)
// and ensures an in-memory entry with a live CommandCh exists.
// workerName must come from the validated token — callers must not trust the name
// the worker declares in its RegisterRequest.
func (r *Registry) Register(ctx context.Context, workerName, runtimeType string, metadata map[string]string) (*WorkerEntry, error) {
	if !slices.Contains(validRuntimeTypes, models.WorkerRuntimeType(runtimeType)) {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedRuntimeType, runtimeType)
	}

	r.registerMu.Lock()
	defer r.registerMu.Unlock()

	if err := r.checkIngressHostFree(ctx, workerName, metadata); err != nil {
		return nil, err
	}

	k := workerKey(workerName)
	r.mu.Lock()
	if _, exists := r.workers[k]; exists {
		r.mu.Unlock()

		return nil, fmt.Errorf("%w: %s", ErrWorkerAlreadyActive, workerName)
	}

	entry := &WorkerEntry{
		WorkerName:  workerName,
		RuntimeType: runtimeType,
		Metadata:    metadata,
		CommandCh:   make(chan *workerpb.Command, commandChannelSize),
		results:     make(map[string]chan *workerpb.CommandResult),
	}
	r.workers[k] = entry
	r.mu.Unlock()

	if r.repo != nil {
		w := &models.Worker{
			Name:        workerName,
			RuntimeType: models.WorkerRuntimeType(runtimeType),
			Status:      models.WorkerStatusReady,
			Message:     "",
			Metadata:    metadataToAny(metadata),
		}
		if err := r.repo.Upsert(ctx, w); err != nil {
			logger.WarningfCtx(ctx, "worker registry: DB upsert failed for %s: %v", workerName, err)
		} else {
			r.mu.Lock()
			entry.DBID = w.ID
			r.mu.Unlock()
		}
	}

	return entry, nil
}

// IngressHost returns the private ingress host a worker holds, lower-cased: the host it reported
// (an OpenShift worker reads it from its Route), or <name>.<domain suffix> for a Podman worker.
// It returns "" for a worker that has none, such as the co-located local worker.
func IngressHost(workerName string, metadata map[string]string) string {
	if host := metadata[workerconstants.MetaKeyClusterHost]; host != "" {
		return strings.ToLower(host)
	}

	if suffix := metadata[workerconstants.MetaKeyDomainSuffix]; suffix != "" {
		return strings.ToLower(workerName + workerconstants.IngressLabelSuffix + "." + suffix)
	}

	return ""
}

// checkIngressHostFree returns ErrIngressHostInUse when a worker other than workerName holds the
// host that metadata claims. It looks at connected workers and at persisted ones, so a worker that
// is only disconnected still keeps its host. The caller must hold registerMu.
func (r *Registry) checkIngressHostFree(ctx context.Context, workerName string, metadata map[string]string) error {
	host := IngressHost(workerName, metadata)
	if host == "" {
		return nil
	}

	self := workerKey(workerName)

	r.mu.RLock()
	for key, e := range r.workers {
		if key != self && IngressHost(e.WorkerName, e.Metadata) == host {
			r.mu.RUnlock()

			return fmt.Errorf("%w: %s is held by %s", ErrIngressHostInUse, host, e.WorkerName)
		}
	}
	r.mu.RUnlock()

	if r.repo == nil {
		return nil
	}

	all, err := r.repo.GetAll(ctx, nil)
	if err != nil {
		return fmt.Errorf("worker registry: list workers to check ingress host: %w", err)
	}

	for i := range all {
		if workerKey(all[i].Name) != self && IngressHost(all[i].Name, metadataToString(all[i].Metadata)) == host {
			return fmt.Errorf("%w: %s is held by %s", ErrIngressHostInUse, host, all[i].Name)
		}
	}

	return nil
}

// Restore re-creates the in-memory entry for a previously-registered worker whose
// record exists in the DB but whose in-memory entry is absent (e.g. after a
// control-plane restart, or after a worker reconnects following a clean disconnect).
// The caller must have already verified the worker's identity via mTLS — this
// method does not consult the token store.
//
// Returns ErrWorkerNotFound if the worker has no DB row or its status is pending
// (it was pre-registered but never completed the bootstrap flow; a cert alone is
// not sufficient proof of identity in that state).
//
// If the worker is already in the in-memory map (concurrent reconnect), the
// existing entry is returned unchanged — Restore is idempotent.
//
// On success the DB status is updated to ready and the new entry is returned.
func (r *Registry) Restore(ctx context.Context, workerName string) (*WorkerEntry, error) {
	k := workerKey(workerName)
	// Fast path: already in memory (e.g. concurrent reconnect races).
	r.mu.RLock()
	if entry, ok := r.workers[k]; ok {
		r.mu.RUnlock()

		return entry, nil
	}
	r.mu.RUnlock()

	if r.repo == nil {
		return nil, ErrWorkerNotFound
	}

	w, err := r.repo.GetByName(ctx, workerName)
	if err != nil {
		return nil, fmt.Errorf("worker registry: DB lookup for %s: %w", workerName, err)
	}
	// Pending means the worker was pre-registered but never completed the initial
	// bootstrap (Register RPC + token exchange). Require the full flow.
	if w == nil || w.Status == models.WorkerStatusPending {
		return nil, ErrWorkerNotFound
	}

	entry := &WorkerEntry{
		DBID:        w.ID,
		WorkerName:  w.Name, // use the DB-stored casing, not the caller-supplied name
		RuntimeType: string(w.RuntimeType),
		Metadata:    metadataToString(w.Metadata),
		CommandCh:   make(chan *workerpb.Command, commandChannelSize),
		results:     make(map[string]chan *workerpb.CommandResult),
	}

	r.mu.Lock()
	// Re-check under write lock to guard against a concurrent Restore.
	if existing, ok := r.workers[k]; ok {
		r.mu.Unlock()

		return existing, nil
	}
	r.workers[k] = entry
	r.mu.Unlock()

	if err := r.repo.Update(ctx, w.ID, repository.WorkerUpdate{Status: utils.Ptr(models.WorkerStatusReady), Message: utils.Ptr("")}); err != nil {
		logger.WarningfCtx(ctx, "worker registry: DB status update failed on restore for %s: %v", workerName, err)
	}

	return entry, nil
}

// Preregister creates a pending DB row for a named worker and returns a single-use
// bootstrap token the operator passes to the worker daemon at startup.
// If a worker already exists and has completed registration (status is not pending,
// e.g. ready or disconnected), ErrWorkerAlreadyExists is returned, requiring the
// operator to delete the decommissioned worker before re-registering.
// If the worker row exists in pending status (preregistered but never completed
// registration), a new token is re-issued.
//
// If the worker is currently active in the in-memory map (i.e. its stream is still
// open), it is evicted first so that the stale connection can no longer update the
// heartbeat on the now-pending row.
func (r *Registry) Preregister(ctx context.Context, workerName string) (string, error) {
	if strings.EqualFold(workerName, workerconstants.WorkerGatewayName) {
		return "", fmt.Errorf("%w: %q", ErrReservedWorkerName, workerName)
	}

	if r.repo == nil {
		return "", fmt.Errorf("worker registry: no repository configured")
	}

	existing, err := r.repo.GetByName(ctx, workerName)
	if err != nil {
		return "", fmt.Errorf("worker registry: DB lookup for %s: %w", workerName, err)
	}
	if existing != nil && existing.Status != models.WorkerStatusPending {
		return "", ErrWorkerAlreadyExists
	}

	// Evict any live in-memory entry so UpdateHeartbeat stops updating the row
	// we are about to reset to pending. Disconnect normalises the key itself.
	r.Disconnect(ctx, workerName)

	w := &models.Worker{
		Name:        workerName,
		RuntimeType: models.WorkerRuntimeTypeUnknown,
		Status:      models.WorkerStatusPending,
		Message:     MsgPendingRegistration,
	}
	if err := r.repo.Upsert(ctx, w); err != nil {
		return "", fmt.Errorf("worker registry: DB upsert failed for %s: %w", workerName, err)
	}

	return r.tokenStore.IssueToken(workerName), nil
}

// List returns all worker rows from the database with optional filters, ordered by registered_at ascending.
func (r *Registry) List(ctx context.Context, req *repository.ListWorkersRequest) ([]models.Worker, error) {
	if r.repo == nil {
		return nil, nil
	}

	return r.repo.GetAll(ctx, req)
}

// GetCount returns the total number of worker rows matching the request from the database.
func (r *Registry) GetCount(ctx context.Context, req *repository.ListWorkersRequest) (int, error) {
	if r.repo == nil {
		return 0, nil
	}

	return r.repo.GetCount(ctx, req)
}

// Get returns the in-memory entry for a connected worker, or false if not found.
func (r *Registry) Get(workerName string) (*WorkerEntry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.workers[workerKey(workerName)]

	return e, ok
}

// Disconnect removes the worker from the in-memory map and marks it disconnected in the DB.
// The DB row is kept so the worker can reconnect and its history is preserved.
func (r *Registry) Disconnect(ctx context.Context, workerName string) {
	k := workerKey(workerName)
	r.mu.Lock()
	entry, ok := r.workers[k]
	if ok {
		delete(r.workers, k)
	}
	r.mu.Unlock()

	if ok && r.repo != nil && entry.DBID != uuid.Nil {
		msg := MsgDisconnected
		if err := r.repo.Update(ctx, entry.DBID, repository.WorkerUpdate{
			Status:  utils.Ptr(models.WorkerStatusDisconnected),
			Message: &msg,
		}); err != nil {
			logger.WarningfCtx(ctx, "worker registry: DB disconnect update failed for %s: %v", workerName, err)
		}
	}
}

// SweepStale fetches all workers from the DB and marks any whose last heartbeat
// has exceeded timeout as disconnected. It is called by the gateway sweeper.
func (r *Registry) SweepStale(ctx context.Context, timeout time.Duration) {
	if r.repo == nil {
		return
	}

	workers, err := r.repo.GetAll(ctx, nil)
	if err != nil {
		logger.WarningfCtx(ctx, "worker registry: sweeper failed to fetch workers: %v", err)

		return
	}

	now := time.Now()

	for _, w := range workers {
		// Pending workers have never connected — they have no heartbeat yet
		// and must not be swept to Disconnected.
		if w.Status == models.WorkerStatusPending || w.Status == models.WorkerStatusDisconnected {
			continue
		}
		if w.LastHeartbeat == nil || now.Sub(*w.LastHeartbeat) > timeout {
			logger.WarningfCtx(ctx, "worker registry: worker %s heartbeat timed out — marking disconnected", w.Name)
			msg := MsgLostHeartbeat
			if err := r.repo.Update(ctx, w.ID, repository.WorkerUpdate{
				Status:  utils.Ptr(models.WorkerStatusDisconnected),
				Message: &msg,
			}); err != nil {
				logger.WarningfCtx(ctx, "worker registry: failed to update stale worker %s: %v", w.Name, err)
			}
		}
	}
}

// UpdateHeartbeat writes the current timestamp to last_heartbeat in the DB for the
// named worker and marks it ready. It is called by the gateway on every heartbeat message.
// Setting the status here recovers a worker the sweeper marked disconnected while its
// stream was still open (or whose in-memory entry survived), since Restore is skipped then.
func (r *Registry) UpdateHeartbeat(ctx context.Context, workerName string) {
	if r.repo == nil {
		return
	}

	r.mu.RLock()
	entry, ok := r.workers[workerKey(workerName)]
	r.mu.RUnlock()

	if !ok || entry.DBID == uuid.Nil {
		return
	}

	now := time.Now()
	if err := r.repo.Update(ctx, entry.DBID, repository.WorkerUpdate{
		LastHeartbeat: &now,
		Status:        utils.Ptr(models.WorkerStatusReady),
		Message:       utils.Ptr(""),
	}); err != nil {
		logger.WarningfCtx(ctx, "worker registry: heartbeat update failed for %s: %v", workerName, err)
	}
}

// Deregister removes the worker from the in-memory map and hard-deletes its DB row by UUID.
// Use this when a worker is permanently decommissioned, not just temporarily offline.
// Returns (true, nil) if a row was deleted, (false, nil) if not found.
func (r *Registry) Deregister(ctx context.Context, id uuid.UUID) (bool, error) {
	// Check for deployed applications before any mutation so that a rejected
	// deregister leaves the registry in its original state.
	if r.repo != nil {
		appIDMap, err := r.repo.GetApplicationIDsByWorkerIDs(ctx, []uuid.UUID{id}, "")
		if err != nil {
			return false, fmt.Errorf("worker registry: failed to check applications for %s: %w", id, err)
		}

		if appIDs := appIDMap[id]; len(appIDs) > 0 {
			return false, ErrWorkerHasApplications
		}
	}

	var found *WorkerEntry

	r.mu.Lock()
	for name, entry := range r.workers {
		if entry.DBID == id {
			found = entry
			delete(r.workers, name)

			break
		}
	}
	r.mu.Unlock()

	if found != nil {
		close(found.CommandCh)
	}

	if r.repo == nil {
		return false, nil
	}

	deleted, err := r.repo.Delete(ctx, id)
	if err != nil {
		return false, fmt.Errorf("worker registry: DB delete failed for %s: %w", id, err)
	}

	return deleted, nil
}

// DeliverResult routes an incoming CommandResult to the waiting RemoteRuntime call.
func (r *Registry) DeliverResult(res *workerpb.CommandResult) {
	r.mu.RLock()
	entry, ok := r.workers[workerKey(res.GetWorkerName())]
	r.mu.RUnlock()
	if ok {
		entry.deliverResult(res)
	}
}

// WaitForResult returns a channel that will receive the result for commandID on workerName.
func (r *Registry) WaitForResult(workerName, commandID string) (chan *workerpb.CommandResult, error) {
	r.mu.RLock()
	entry, ok := r.workers[workerKey(workerName)]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("worker %s not connected", workerName)
	}

	return entry.waitForResult(commandID), nil
}

// WorkerCommandChannel returns the command channel for the named worker.
// It satisfies the stream.WorkerRegistry interface.
func (r *Registry) WorkerCommandChannel(workerName string) (chan *workerpb.Command, bool) {
	r.mu.RLock()
	entry, ok := r.workers[workerKey(workerName)]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}

	return entry.CommandCh, true
}

// WorkerRuntimeType returns the runtime type string for the named worker.
// It satisfies the stream.WorkerRegistry interface.
func (r *Registry) WorkerRuntimeType(workerName string) (string, bool) {
	r.mu.RLock()
	entry, ok := r.workers[workerKey(workerName)]
	r.mu.RUnlock()
	if !ok {
		return "", false
	}

	return entry.RuntimeType, true
}

// WorkerMetadata returns the metadata map for the named worker.
// It satisfies the stream.WorkerRegistry interface.
func (r *Registry) WorkerMetadata(workerName string) (map[string]string, bool) {
	r.mu.RLock()
	entry, ok := r.workers[workerKey(workerName)]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}

	return entry.Metadata, true
}

// WorkerID returns the database UUID assigned to the named worker at registration
// time. Returns (uuid.Nil, false) if the worker is not currently connected.
func (r *Registry) WorkerID(workerName string) (uuid.UUID, bool) {
	r.mu.RLock()
	entry, ok := r.workers[workerKey(workerName)]
	r.mu.RUnlock()
	if !ok {
		return uuid.Nil, false
	}

	return entry.DBID, true
}

// WorkerNameByID returns the name of the worker whose DBID matches id.
// Scans the in-memory map under a read lock — O(n) but n is tiny in practice.
// Returns ("", false) if no connected worker has that ID.
func (r *Registry) WorkerNameByID(id uuid.UUID) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, entry := range r.workers {
		if entry.DBID == id {
			return entry.WorkerName, true
		}
	}

	return "", false
}

// WorkerInfoByID returns the name and runtime-type string for the given worker UUID.
// It checks the live in-memory cache first; if the worker is disconnected it falls
// back to the DB (when repo is available) so callers always get a useful name.
// Returns ("", "") when the worker cannot be found in either source.
func (r *Registry) WorkerInfoByID(ctx context.Context, id uuid.UUID) (name, runtimeType string) {
	r.mu.RLock()
	for _, entry := range r.workers {
		if entry.DBID == id {
			r.mu.RUnlock()

			return entry.WorkerName, entry.RuntimeType
		}
	}
	r.mu.RUnlock()

	// Not in the live cache — try the DB for disconnected workers.
	if r.repo != nil {
		if w, err := r.repo.GetByID(ctx, id); err == nil && w != nil {
			return w.Name, string(w.RuntimeType)
		}
	}

	return "", ""
}

// IsWorkerConnected checks the in-memory cache first, then confirms status=ready
// in the DB. Returns false if the worker is absent from the cache, not found in
// the DB, or has any status other than ready.
// When repo is nil (New was called without a DB — tests only) the cache check
// is the sole authority.
// It satisfies the stream.WorkerRegistry interface.
func (r *Registry) IsWorkerConnected(ctx context.Context, workerName string) bool {
	r.mu.RLock()
	_, inCache := r.workers[workerKey(workerName)]
	r.mu.RUnlock()

	if !inCache {
		return false
	}

	if r.repo == nil {
		return true
	}

	w, err := r.repo.GetByName(ctx, workerName)
	if err != nil || w == nil {
		return false
	}

	return w.Status == models.WorkerStatusReady
}

// ──────────────────────────────────────────────────────────────────────────────
// Internal helpers
// ──────────────────────────────────────────────────────────────────────────────

// workerKey returns the canonical map key for a worker name: lowercase of name.
// The WorkerEntry.WorkerName field always stores the original casing.
func workerKey(name string) string {
	return strings.ToLower(name)
}

// metadataToAny converts a map[string]string (from proto) to map[string]any (for the DB model).
func metadataToAny(m map[string]string) map[string]any {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}

// metadataToString converts a map[string]any (from the DB model) back to map[string]string
// for use in a WorkerEntry. Non-string values are converted via fmt.Sprintf.
func metadataToString(m map[string]any) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		} else {
			out[k] = fmt.Sprintf("%v", v)
		}
	}

	return out
}

// ValidateToken checks a bootstrap token, marks it used, and returns the worker name it was
// issued for. Exposed on Registry so callers (gateway, tests) do not need to hold a
// separate TokenStore reference.
func (r *Registry) ValidateToken(token string) (string, error) {
	return r.tokenStore.Validate(token)
}
