package openshift

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	apimodels "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	deploymentauth "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/auth"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/modelphase"
	deploymenttypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/deployment/types"
	openshiftutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/utils/openshift"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/models"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/db/repository"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	helmutil "github.com/project-ai-services/ai-services/internal/pkg/helm"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	remoteruntime "github.com/project-ai-services/ai-services/internal/pkg/runtime/remote"
	k8sutils "github.com/project-ai-services/ai-services/internal/pkg/utils/k8s"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
)

// Type aliases for deployment plan types.
type (
	DeploymentPlan = deploymenttypes.DeploymentPlan
	ComponentPlan  = deploymenttypes.ComponentPlan
	ServicePlan    = deploymenttypes.ServicePlan
)

// OpenShiftDeployer implements deployment execution for the OpenShift runtime using Helm.
type OpenShiftDeployer struct {
	runtime         runtime.Runtime
	helm            helmutil.HelmManager
	catalogProvider *catalog.CatalogProvider
	appRepo         repository.ApplicationRepository
	serviceRepo     repository.ServiceRepository
	componentRepo   repository.ComponentRepository
	// models runs the download and deploy phases of the model components of a plan.
	models      *modelphase.Runner
	credentials deploymentauth.CredentialProvisioner
}

// WithCredentialProvisioner sets the source of per-deployment service credentials (DA2) and
// returns the deployer. A nil provisioner means no credential is created.
func (d *OpenShiftDeployer) WithCredentialProvisioner(p deploymentauth.CredentialProvisioner) *OpenShiftDeployer {
	d.credentials = p

	return d
}

// NewOpenShiftDeployer creates a deployer for the OpenShift runtime.
// The HelmManager is resolved in ExecuteDeployment once the application
// namespace is known from the plan.
func NewOpenShiftDeployer(
	rt runtime.Runtime,
	catalogProvider *catalog.CatalogProvider,
	appRepo repository.ApplicationRepository,
	serviceRepo repository.ServiceRepository,
	componentRepo repository.ComponentRepository,
	models *modelphase.Runner,
) *OpenShiftDeployer {
	return &OpenShiftDeployer{
		runtime:         rt,
		catalogProvider: catalogProvider,
		appRepo:         appRepo,
		serviceRepo:     serviceRepo,
		componentRepo:   componentRepo,
		models:          models,
	}
}

// ExecuteDeployment executes the deployment plan in three ordered phases:
//  0. Prerequisites: pre-requisite charts (ServingRuntimes etc.) installed once per namespace
//  1. Components: the component Helm charts and the model components, which the model service
//     deploys (concurrent, each waits for Ready)
//  2. Services: service Helm charts (concurrent, each waits for Ready)
func (d *OpenShiftDeployer) ExecuteDeployment(
	ctx context.Context,
	plan *DeploymentPlan,
	_ apimodels.CreateApplicationRequest,
) error {
	ns := plan.Namespace

	// Every install into the application namespace labels it first (the namespace is created by
	// the first one): the NetworkPolicies admit only labeled application namespaces.
	d.helm = openshiftutils.NewHelmManager(d.runtime, ns, helmutil.WithNamespaceLabels(map[string]string{
		constants.ApplicationNamespaceLabelKey: constants.ApplicationNamespaceLabelValue,
	}))

	logger.InfofCtx(ctx, "Starting OpenShift deployment for '%s' in namespace '%s'\n",
		plan.ApplicationName, ns)

	// Update application status to Deploying
	if err := catalogutils.UpdateApplicationStatus(ctx, d.appRepo, plan.ApplicationID, models.ApplicationStatusDeploying, catalogutils.DeployingStatusMessage(plan.IsArchitecture)); err != nil {
		logger.ErrorfCtx(ctx, "Failed to update application status to Deploying: %v\n", err)
	}

	// Phase 0: Deploy prerequisites (ServingRuntimes etc.), idempotent, once per namespace
	if err := openshiftutils.DeployPrerequisites(ctx, d.helm); err != nil {
		// The models were recorded as Downloading and will now never be started.
		d.models.Fail(ctx, plan, err)
		catalogutils.HandleDeploymentStepError(ctx, d.appRepo, plan.ApplicationID, "Prerequisites deployment failed", err)

		return err
	}

	// Phase 1: Deploy the components concurrently via Helm, the model components through the model
	// service. There is no model download phase on OpenShift: the cluster pulls the images and the
	// model weights itself when it starts them.
	if err := d.deployComponentsConcurrently(ctx, plan); err != nil {
		catalogutils.HandleDeploymentStepError(ctx, d.appRepo, plan.ApplicationID, "Component deployment failed", err)

		return err
	}

	// Phase 2: Deploy services concurrently via Helm.
	if err := d.deployServicesConcurrently(ctx, plan); err != nil {
		catalogutils.HandleDeploymentStepError(ctx, d.appRepo, plan.ApplicationID, "Service deployment failed", err)

		return err
	}

	// Update application status to Running
	if err := catalogutils.UpdateApplicationStatus(ctx, d.appRepo, plan.ApplicationID, models.ApplicationStatusRunning, "Deployment completed successfully"); err != nil {
		logger.ErrorfCtx(ctx, "Failed to update application status to Running: %v\n", err)
	}

	logger.InfofCtx(ctx, "OpenShift deployment completed successfully for '%s'\n", plan.ApplicationName)

	return nil
}

// deployComponentsConcurrently installs all component Helm charts in parallel and waits for all
// to become Ready before returning. The model components are deployed by the model service.
func (d *OpenShiftDeployer) deployComponentsConcurrently(ctx context.Context, plan *DeploymentPlan) error {
	return catalogutils.RunConcurrently(
		ctx,
		plan.ComponentIDs(),
		func(ctx context.Context, hash string) error {
			comp := plan.Components[hash]
			if comp.IsModel() {
				return d.models.DeployModel(ctx, plan, comp)
			}

			return d.deployComponent(ctx, plan, comp)
		},
		plan.ComponentStatusFunc(d.componentRepo, models.ComponentStatusError),
		plan.ComponentStatusFunc(d.componentRepo, models.ComponentStatusRunning),
	)
}

// deployComponent installs or upgrades the Helm chart for a single component,
// then registers the deterministic KServe predictor endpoint in the database.
func (d *OpenShiftDeployer) deployComponent(ctx context.Context, plan *DeploymentPlan, comp *ComponentPlan) error {
	componentKey := fmt.Sprintf("%s/%s", comp.ComponentType, comp.ProviderID)

	fsys, err := d.catalogProvider.GetItemFS(componentKey)
	if err != nil {
		return fmt.Errorf("failed to get filesystem for component %s: %w", componentKey, err)
	}

	release := catalogutils.HelmReleaseName(plan.ApplicationID, strings.ReplaceAll(comp.ComponentType, "_", "-"))
	if err := openshiftutils.InstallChart(ctx, d.helm, release, comp.CatalogPath, fsys, comp.Values, comp.DatabaseID.String()); err != nil {
		return err
	}

	// The InferenceService is named after the component type.
	if err := openshiftutils.WaitForInferenceService(ctx, d.runtime, fsys, comp.CatalogPath, comp.ComponentType); err != nil {
		return err
	}

	if err := d.updateComponentEndpoint(ctx, plan, comp); err != nil {
		// Non-fatal: log and continue — deployment itself succeeded.
		logger.ErrorfCtx(ctx, "Failed to update component %s endpoint in DB: %v\n", comp.ComponentType, err)
	}

	return nil
}

// deployServicesConcurrently installs all service Helm charts in parallel and waits for all pods
// to become Ready.
func (d *OpenShiftDeployer) deployServicesConcurrently(ctx context.Context, plan *DeploymentPlan) error {
	// The catalog auth settings are the same for every service in the namespace, so store them
	// once in a shared secret that the service pods read, before any of them starts.
	workerCaddyHost, err := d.workerCaddyHost()
	if err != nil {
		return err
	}

	if err := deploymentauth.EnsureOpenShiftCatalogAuthSecret(ctx, d.runtime, workerCaddyHost); err != nil {
		return err
	}

	// Build id → dbID index so RunConcurrently can track status per service.
	items := make(map[string]uuid.UUID, len(plan.Services))
	for id, svc := range plan.Services {
		items[id] = svc.DatabaseID
	}

	return catalogutils.RunConcurrently(
		ctx,
		items,
		func(ctx context.Context, id string) error {
			return d.deployService(ctx, plan, plan.Services[id])
		},
		func(ctx context.Context, dbID uuid.UUID, msg string) error {
			return catalogutils.UpdateServiceStatus(ctx, d.serviceRepo, dbID, models.ServiceStatusError, msg)
		},
		func(ctx context.Context, dbID uuid.UUID, msg string) error {
			return catalogutils.UpdateServiceStatus(ctx, d.serviceRepo, dbID, models.ServiceStatusRunning, msg)
		},
	)
}

// workerCaddyHost returns the in-cluster host of the Caddy of the remote cluster the services are
// deployed to, through which they reach the catalog, or "" when they are deployed in the catalog's
// own cluster. The local worker is also driven through a RemoteRuntime, but it shares the control
// plane's cluster and has no Caddy of its own, so it reaches the catalog on its Service name.
func (d *OpenShiftDeployer) workerCaddyHost() (string, error) {
	rt, ok := d.runtime.(*remoteruntime.RemoteRuntime)
	if !ok || strings.EqualFold(rt.WorkerName(), workerconstants.LocalWorkerName) {
		return "", nil
	}

	return deploymentauth.WorkerCaddyHost(rt.WorkerName(), rt.WorkerMetadata())
}

// deployService installs or upgrades the Helm chart for a single service,
// then reads the OpenShift Routes for the release and stores endpoints in the database.
func (d *OpenShiftDeployer) deployService(ctx context.Context, plan *DeploymentPlan, svc *ServicePlan) error {
	releaseName := catalogutils.HelmReleaseName(plan.ApplicationID, svc.CatalogID)

	deploymentauth.InjectServiceAuthValues(svc.CatalogID, svc.Values)

	// Provision the service credential, if the asset declares one, and hand the chart only the
	// name of the Secret that holds it, so the credential never reaches the Helm release.
	// Roll it back if the install fails.
	scopedProvider, err := d.catalogProvider.WithRuntime(d.runtime.Type().String())
	if err != nil {
		return fmt.Errorf("failed to scope catalog provider for runtime %q: %w", d.runtime.Type(), err)
	}
	credSpecs, err := scopedProvider.LoadServiceCredentialSpecs(svc.CatalogID)
	if err != nil {
		return err
	}
	credSecrets, err := deploymentauth.ProvisionCredentialSecrets(ctx, credSpecs, svc.CatalogID, svc.DatabaseID.String(), svc.Values, d.credentials, d.runtime)
	if err != nil {
		return err
	}
	deployed := false
	defer func() {
		if !deployed {
			credSecrets.Rollback(ctx)
		}
	}()

	fsys, err := d.catalogProvider.GetItemFS(svc.CatalogID)
	if err != nil {
		return fmt.Errorf("failed to get filesystem for service %s: %w", svc.CatalogID, err)
	}

	if err := openshiftutils.InstallChart(ctx, d.helm, releaseName, svc.CatalogPath, fsys, svc.Values, svc.DatabaseID.String()); err != nil {
		return err
	}

	deployed = true

	if err := d.registerServiceEndpoints(ctx, plan, releaseName, svc); err != nil {
		// Non-fatal: log and continue — deployment itself succeeded.
		logger.ErrorfCtx(ctx, "Failed to register service %s endpoints in DB: %v\n", svc.CatalogID, err)
	}

	return nil
}

// registerServiceEndpoints reads the OpenShift Routes created for the given Helm release,
// writes them as HTTPS endpoints into the service database record, and also stores the
// internal cluster-DNS endpoint (type: "internal").
// Routes are identified by the label "ai-services.io/service: <releaseName>".
func (d *OpenShiftDeployer) registerServiceEndpoints(ctx context.Context, plan *DeploymentPlan, releaseName string, svc *ServicePlan) error {
	labelSelector := fmt.Sprintf("ai-services.io/service=%s", releaseName)
	routes, err := d.runtime.ListRoutes(ctx, labelSelector)
	if err != nil {
		return fmt.Errorf("failed to list routes for release %s: %w", releaseName, err)
	}

	if len(routes) == 0 {
		logger.InfofCtx(ctx, "No routes found for release %s, skipping endpoint registration\n", releaseName)

		return nil
	}

	ns := catalogutils.AppNamespace(plan.ApplicationID)
	endpoints := make([]map[string]any, 0, len(routes)+1)

	for _, route := range routes {
		if route.HostPort == "" {
			continue
		}

		endpointType := route.Labels[constants.EndpointTypeLabelKey]
		endpoints = append(endpoints, map[string]any{
			"type": endpointType,
			"url":  catalogutils.ServiceEndpointURL(endpointType, fmt.Sprintf("https://%s", route.HostPort)),
		})

		// For the api-type route, also derive the internal cluster-DNS endpoint
		// Use route.ServiceName (the K8s Service the route points to) as the hostname —
		// not releaseName, which is the Helm release name and has no corresponding Service.
		if route.Labels[constants.EndpointTypeLabelKey] == "api" && route.TargetPort != "" && route.ServiceName != "" {
			internalURL := fmt.Sprintf("http://%s:%s", k8sutils.ServiceDNS(route.ServiceName, ns), route.TargetPort)
			endpoints = append(endpoints, map[string]any{
				"type": "internal",
				"url":  internalURL,
			})
		}
	}

	if len(endpoints) == 0 {
		return nil
	}

	if err := d.serviceRepo.UpdateEndpoints(ctx, svc.DatabaseID, endpoints); err != nil {
		return fmt.Errorf("failed to update endpoints for service %s: %w", svc.CatalogID, err)
	}

	logger.InfofCtx(ctx, "Registered %d route endpoint(s) for service %s\n", len(endpoints), svc.CatalogID)

	return nil
}

// updateComponentEndpoint writes the deterministic KServe predictor DNS endpoint
// into the component database record.
// KServe (RawDeployment) creates a Service named "<inferenceServiceName>-predictor" in the namespace.
func (d *OpenShiftDeployer) updateComponentEndpoint(ctx context.Context, plan *DeploymentPlan, comp *ComponentPlan) error {
	ns := plan.Namespace
	if comp.DatabaseID == uuid.Nil {
		return nil
	}

	url := "http://" + openshiftutils.PredictorAddress(comp.ComponentType, ns)

	endpoints := []map[string]any{
		{
			"type": "service",
			"url":  url,
		},
	}

	if err := d.componentRepo.UpdateEndpoints(ctx, comp.DatabaseID, endpoints); err != nil {
		return fmt.Errorf("failed to update endpoints for component %s: %w", comp.ComponentType, err)
	}

	logger.InfofCtx(ctx, "Registered KServe predictor endpoint for component %s: %s\n", comp.ComponentType, url)

	return nil
}
