package resources

import (
	"context"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	apimodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/worker"
	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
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
func (g *Getter) GetResources(ctx context.Context, row *dbrepo.ModelRow) (*apimodels.ModelResourcesResponse, error) {
	totals := catalogutils.NewResourceTotals()

	if row.DeploymentType == catalogconstants.DeploymentTypeRemote {
		return totals.Response(), nil
	}

	workerName := worker.DefaultName(row.WorkerName)

	rt, err := g.workers.NewRuntime(ctx, workerName, catalogutils.ModelsNamespace())
	if err != nil {
		logger.ErrorfCtx(ctx, "failed to reach worker %q: %v", workerName, err)

		return nil, validators.Unprocessable("cannot reach worker %q", workerName)
	}

	if err := totals.AddComponent(ctx, rt, g.catalogProvider, row.ComponentType, row.Provider, row.ID.String()); err != nil {
		return nil, err
	}

	return totals.Response(), nil
}
