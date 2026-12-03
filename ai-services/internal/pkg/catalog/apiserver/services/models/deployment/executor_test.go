package deployment

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/models/deployment/types"
	dbmodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statusRecorder records every status the executor writes. Only UpdateStatus is implemented; any
// other repository call would panic, which is what the tests want for unexpected writes.
type statusRecorder struct {
	dbrepo.ComponentRepository
	mu       sync.Mutex
	statuses []dbmodels.ComponentStatus
}

func (r *statusRecorder) UpdateStatus(_ context.Context, _ uuid.UUID, status dbmodels.ComponentStatus, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.statuses = append(r.statuses, status)

	return nil
}

func (r *statusRecorder) recorded() []dbmodels.ComponentStatus {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]dbmodels.ComponentStatus(nil), r.statuses...)
}

// failingDeployer fails Prepare with err and never reaches Start.
type failingDeployer struct{ err error }

func (failingDeployer) Check(context.Context, runtime.Runtime, []*types.LocalPlan) error { return nil }

func (d failingDeployer) Prepare(context.Context, *types.LocalPlan) error { return d.err }

func (failingDeployer) Start(context.Context, *types.LocalPlan) (types.ModelEndpoints, error) {
	return types.ModelEndpoints{}, errors.New("Start must not be reached")
}

func newPlan(d types.Deployer) *types.LocalPlan {
	return &types.LocalPlan{ComponentID: uuid.New(), Deployer: d}
}

// A deployment that fails for a real reason is recorded as Error.
func TestExecuteLocal_FailureIsRecorded(t *testing.T) {
	repo := &statusRecorder{}
	e := &ModelExecutor{componentRepo: repo}

	e.ExecuteLocal(context.Background(), newPlan(failingDeployer{err: errors.New("image pull failed")}))

	assert.Equal(t, []dbmodels.ComponentStatus{dbmodels.ComponentStatusError}, repo.recorded())
}

// A cancelled deployment means the model is being deleted. The executor must leave the status
// alone: writing Error would overwrite the Deleting status that the deletion has saved.
func TestExecuteLocal_CancelledDeploymentLeavesStatusAlone(t *testing.T) {
	repo := &statusRecorder{}
	e := &ModelExecutor{componentRepo: repo}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	e.ExecuteLocal(ctx, newPlan(failingDeployer{err: context.Canceled}))

	assert.Empty(t, repo.recorded(), "a cancelled deployment must not write any status")
}

// Only a cancellation is silent. A timeout is still a failure and must be recorded.
func TestExecuteLocal_DeadlineExceededIsStillAFailure(t *testing.T) {
	repo := &statusRecorder{}
	e := &ModelExecutor{componentRepo: repo}

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)

	e.ExecuteLocal(ctx, newPlan(failingDeployer{err: context.DeadlineExceeded}))

	assert.Equal(t, []dbmodels.ComponentStatus{dbmodels.ComponentStatusError}, repo.recorded())
}
