package repository

import (
	"fmt"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	appservice "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/repository/application_service"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deletion"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment"
	deploymentauth "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/auth"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/worker"
	dbrepo "github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/validators"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/stream"
)

// ValidationError represents a validation error with HTTP status code.
// Re-exported from the applicationservice subpackage so callers use repository.ValidationError.
type ValidationError = appservice.ValidationError

// ListApplicationsRequest re-exported from the applicationservice subpackage.
type ListApplicationsRequest = appservice.ListApplicationsRequest

// DeleteApplicationResponse re-exported from the applicationservice subpackage.
type DeleteApplicationResponse = appservice.DeleteApplicationResponse

// ValidatePaginationParams re-exported from the applicationservice subpackage.
func ValidatePaginationParams(page, pageSize int) (int, int, error) {
	return appservice.ValidatePaginationParams(page, pageSize)
}

// LoadAppWithOwnership re-exported from the applicationservice subpackage so callers
// outside that package (e.g. datasource_service) can use repository.LoadAppWithOwnership.
var LoadAppWithOwnership = appservice.LoadAppWithOwnership

// NewApplicationService creates the appropriate ApplicationServiceInterface implementation
// based on the runtime type. It is the single construction point for the apiserver.
//
// reg wires the worker registry into the deployment executor so that requests
// carrying a non-empty WorkerName are routed to the named remote worker over the
// gRPC CommandStream. This applies to both Podman and OpenShift local runtimes.
//
// connectorRepo and datasourceSvc enable the two datasource-in-deploy-flow features:
//   - connectorRepo is wired into ApplicationValidator so that connector refs supplied
//     in the create request are validated against the DB before deployment begins.
//   - datasourceSvc is wired into ApplicationServiceBase so that after a successful
//     deployment the connectors are automatically attached to eligible services.
//
// Both parameters may be nil. When connectorRepo is nil, create requests that carry
// connector refs are rejected with an error; requests without connector refs are unaffected.
// When datasourceSvc is nil, post-deploy connector attachment is skipped.
//
// models runs every phase (plan, record, download, deploy, fail) of the model components of an
// application. When it is nil, model components are deployed like any other component.
func NewApplicationService(
	appRepo dbrepo.ApplicationRepository,
	serviceRepo dbrepo.ServiceRepository,
	componentRepo dbrepo.ComponentRepository,
	serviceDependencyRepo dbrepo.ServiceDependencyRepository,
	provider *catalog.CatalogProvider,
	runtimeType runtimeTypes.RuntimeType,
	reg stream.WorkerRegistry,
	connectorRepo dbrepo.ConnectorRepository,
	datasourceSvc appservice.DatasourceConnector,
	models deployment.ModelManager,
	credentials deploymentauth.CredentialProvisioner,
) ApplicationServiceInterface {
	if runtimeType != runtimeTypes.RuntimeTypePodman && runtimeType != runtimeTypes.RuntimeTypeOpenShift {
		panic(fmt.Sprintf("unsupported runtime type %q", runtimeType))
	}

	validator := validators.NewApplicationValidator(provider)
	if connectorRepo != nil {
		validator = validator.WithConnectorRepo(connectorRepo)
	}

	workers := worker.NewResolver(reg)

	return &appservice.ApplicationServiceBase{
		AppRepo:               appRepo,
		ServiceRepo:           serviceRepo,
		ComponentRepo:         componentRepo,
		ConnectorRepo:         connectorRepo,
		ServiceDependencyRepo: serviceDependencyRepo,
		Provider:              provider,
		DeploymentPlanner:     deployment.NewDeploymentPlanner(provider, workers, models),
		DeploymentExecutor:    deployment.NewDeploymentExecutor(provider, appRepo, serviceRepo, componentRepo, workers, models).WithCredentialProvisioner(credentials),
		DeletionExecutor:      deletion.NewDeletionExecutor(appRepo, serviceRepo, componentRepo, serviceDependencyRepo).WithCredentialRevoker(credentials),
		Validator:             validator,
		DeploymentRegistry:    appservice.NewDeploymentRegistry(),
		Workers:               workers,
		DatasourceService:     datasourceSvc,
		Models:                models,
	}
}
