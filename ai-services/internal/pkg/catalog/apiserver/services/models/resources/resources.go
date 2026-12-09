package resources

import (
	"context"
	"fmt"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/worker"
	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
)

// Getter retrieves the CPU, memory and accelerator usage of a model.
type Getter struct {
	workers         worker.Resolver
	catalogProvider *catalog.CatalogProvider
}

// New creates a new Getter.
func New(workers worker.Resolver, catalogProvider *catalog.CatalogProvider) *Getter {
	return &Getter{
		workers:         workers,
		catalogProvider: catalogProvider,
	}
}

// GetResources returns the allocated and used resources of a model row. It reports them the same
// way as an application does: the allocation comes from the provider's runtime metadata, the usage
// from the model's pods.
//
// A remote model only exists as a connector and runs no pods on a worker, so it reports zeros.
func (g *Getter) GetResources(ctx context.Context, row *dbrepo.ModelRow) (*types.ApplicationResourcesResponse, error) {
	totals := catalogutils.NewResourceTotals()

	if row.DeploymentType == catalogconstants.DeploymentTypeRemote {
		return totals.Response(), nil
	}

	workerName := worker.DefaultName(row.WorkerName)

	rt, err := g.workers.NewRuntime(ctx, workerName, catalogutils.ModelsNamespace())
	if err != nil {
		return nil, validators.Unprocessable("cannot reach worker %q: %v", workerName, err)
	}

	scopedProvider, err := g.catalogProvider.WithRuntime(rt.Type().String())
	if err != nil {
		return nil, fmt.Errorf("failed to scope catalog provider for runtime %q: %w", rt.Type().String(), err)
	}

	runtimeMetadata, err := scopedProvider.LoadComponentRuntimeMetadata(row.ComponentType, row.Provider)
	if err != nil {
		return nil, fmt.Errorf("failed to load runtime metadata for model %s/%s: %w", row.ComponentType, row.Provider, err)
	}

	totals.AddAllocated(runtimeMetadata)

	if err := totals.AddUsedByTemplateID(ctx, rt, row.ID.String()); err != nil {
		return nil, fmt.Errorf("failed to get used resources for model %s: %w", row.ID, err)
	}

	return totals.Response(), nil
}
