package deployment

import (
	"context"
	"fmt"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	apimodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	deploymentauth "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/auth"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/modelphase"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/repository/openshift"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/repository/podman"
	deploymenttypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/types"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/worker"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	openshiftRuntime "github.com/project-ai-services/ai-services/internal/pkg/runtime/openshift"
	podmanRuntime "github.com/project-ai-services/ai-services/internal/pkg/runtime/podman"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
)

// DeploymentExecutor orchestrates the execution of an already-planned
// deployment, routing to the correct runtime-specific deployer.
type DeploymentExecutor struct {
	catalogProvider *catalog.CatalogProvider
	appRepo         repository.ApplicationRepository
	serviceRepo     repository.ServiceRepository
	componentRepo   repository.ComponentRepository
	// workers resolves a RemoteRuntime for worker deployments.
	workers worker.Resolver
	// models runs the model phases of an application's model components, and points the services
	// at the models through the model gateway.
	models *modelphase.Runner
	// credentials creates per-deployment service credentials (DA2). May be nil.
	credentials deploymentauth.CredentialProvisioner
}

// WithCredentialProvisioner sets the source of per-deployment service credentials and
// returns the executor.
func (e *DeploymentExecutor) WithCredentialProvisioner(p deploymentauth.CredentialProvisioner) *DeploymentExecutor {
	e.credentials = p

	return e
}

// NewDeploymentExecutor creates a new DeploymentExecutor instance. models runs the model
// components of a plan and gives the services access to them; it may be nil when no plan has model
// components.
func NewDeploymentExecutor(
	catalogProvider *catalog.CatalogProvider,
	appRepo repository.ApplicationRepository,
	serviceRepo repository.ServiceRepository,
	componentRepo repository.ComponentRepository,
	workers worker.Resolver,
	models deploymenttypes.ModelManager,
) *DeploymentExecutor {
	return &DeploymentExecutor{
		catalogProvider: catalogProvider,
		appRepo:         appRepo,
		serviceRepo:     serviceRepo,
		componentRepo:   componentRepo,
		workers:         workers,
		models:          modelphase.New(models),
	}
}

// ExecuteWithPlan runs the deployment described by plan. DB records have
// already been written by the caller before this is invoked.
func (e *DeploymentExecutor) ExecuteWithPlan(
	ctx context.Context,
	plan *DeploymentPlan,
	req apimodels.CreateApplicationRequest,
) error {
	if err := e.executeDeployment(ctx, plan, req); err != nil {
		return fmt.Errorf("failed to execute deployment: %w", err)
	}

	return nil
}

// executeDeployment routes to the correct deployer based on plan.WorkerName and
// plan.RuntimeType, which are both set by PlanDeployment.
func (e *DeploymentExecutor) executeDeployment(
	ctx context.Context,
	plan *DeploymentPlan,
	req apimodels.CreateApplicationRequest,
) error {
	// Route through worker when a worker name is set (includes "Local").
	if plan.WorkerName != "" {
		return e.executeWorkerDeployment(ctx, plan, req)
	}

	// ── Local deployment ──────────────────────────────────────────────────────
	switch types.RuntimeType(plan.RuntimeType) {
	case types.RuntimeTypePodman:
		return e.executePodmanDeployment(ctx, plan, req)
	case types.RuntimeTypeOpenShift:
		return e.executeOpenShiftDeployment(ctx, plan, req)
	default:
		return fmt.Errorf("unsupported runtime type: %s", plan.RuntimeType)
	}
}

// executeWorkerDeployment dispatches a deployment to a named remote worker.
// Resolves the worker's runtime type from the registry, builds a RemoteRuntime
// that forwards all calls over the gRPC CommandStream, then delegates to the
// appropriate deployer (Podman or OpenShift).
func (e *DeploymentExecutor) executeWorkerDeployment(
	ctx context.Context,
	plan *DeploymentPlan,
	req apimodels.CreateApplicationRequest,
) error {
	// RemoteRuntime forwards every call over the gRPC CommandStream — the
	// deployer does not need to know it is talking to a remote machine.
	rt, err := e.workers.NewRuntime(ctx, plan.WorkerName, plan.Namespace)
	if err != nil {
		return err
	}

	workerType := rt.Type()

	switch workerType {
	case types.RuntimeTypePodman:
		return e.runPodmanDeployer(ctx, plan, req, rt)
	case types.RuntimeTypeOpenShift:
		return e.runOpenShiftDeployer(ctx, plan, req, rt)
	default:
		return fmt.Errorf("worker %q has unsupported runtime type %q", plan.WorkerName, workerType)
	}
}

// runPodmanDeployer creates a PodmanDeployer backed by the RemoteRuntime.
func (e *DeploymentExecutor) runPodmanDeployer(
	ctx context.Context,
	plan *DeploymentPlan,
	req apimodels.CreateApplicationRequest,
	rt runtime.Runtime,
) error {
	deployer := podman.NewPodmanDeployer(rt, e.catalogProvider, e.appRepo, e.serviceRepo, e.componentRepo, e.models).
		WithCredentialProvisioner(e.credentials)

	return deployer.ExecuteDeployment(ctx, plan, req)
}

// runOpenShiftDeployer creates an OpenShiftDeployer backed by the given runtime.
// HelmManager is resolved inside NewOpenShiftDeployer based on the runtime type.
func (e *DeploymentExecutor) runOpenShiftDeployer(
	ctx context.Context,
	plan *DeploymentPlan,
	req apimodels.CreateApplicationRequest,
	rt runtime.Runtime,
) error {
	deployer := openshift.NewOpenShiftDeployer(rt, e.catalogProvider, e.appRepo, e.serviceRepo, e.componentRepo, e.models).
		WithCredentialProvisioner(e.credentials)

	return deployer.ExecuteDeployment(ctx, plan, req)
}

// executePodmanDeployment executes deployment for local Podman runtime.
func (e *DeploymentExecutor) executePodmanDeployment(
	ctx context.Context,
	plan *DeploymentPlan,
	req apimodels.CreateApplicationRequest,
) error {
	// Initialize Podman runtime client
	rt, err := podmanRuntime.NewPodmanClient()
	if err != nil {
		return fmt.Errorf("failed to initialize Podman runtime: %w", err)
	}

	// Create podman deployer
	deployer := podman.NewPodmanDeployer(
		rt,
		e.catalogProvider,
		e.appRepo,
		e.serviceRepo,
		e.componentRepo,
		e.models,
	).WithCredentialProvisioner(e.credentials)

	// Execute deployment - handles both architectures and standalone services
	return deployer.ExecuteDeployment(ctx, plan, req)
}

// executeOpenShiftDeployment executes deployment for the OpenShift runtime via Helm.
func (e *DeploymentExecutor) executeOpenShiftDeployment(
	ctx context.Context,
	plan *DeploymentPlan,
	req apimodels.CreateApplicationRequest,
) error {
	// Initialize OpenShift runtime client scoped to the application's namespace
	// so that ListRoutes, ListPods etc. query the correct namespace.
	ns := plan.Namespace
	rt, err := openshiftRuntime.NewOpenshiftClientWithNamespace(ns)
	if err != nil {
		return fmt.Errorf("failed to initialize OpenShift runtime: %w", err)
	}

	// Create openshift deployer
	deployer := openshift.NewOpenShiftDeployer(
		rt,
		e.catalogProvider,
		e.appRepo,
		e.serviceRepo,
		e.componentRepo,
		e.models,
	).WithCredentialProvisioner(e.credentials)

	return deployer.ExecuteDeployment(ctx, plan, req)
}

// Made with Bob
