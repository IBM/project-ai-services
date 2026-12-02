package openshift

import (
	"context"
	"fmt"
	"time"

	"github.com/project-ai-services/ai-services/assets"
	openshiftutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/utils/openshift"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/catalogns"
	catalogconstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	"github.com/project-ai-services/ai-services/internal/pkg/helm"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	runtimetypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/spinner"
	helmutils "github.com/project-ai-services/ai-services/internal/pkg/utils/helm"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	workeropenshift "github.com/project-ai-services/ai-services/internal/pkg/worker/uninstall/openshift"

	deployutils "github.com/project-ai-services/ai-services/internal/pkg/worker/deploy/utils"
	workertypes "github.com/project-ai-services/ai-services/internal/pkg/worker/types"
	"helm.sh/helm/v4/pkg/chart"
)

const (
	// workerHelmTimeout is intentionally short: we want the install process to
	// exit early so we can inspect the container logs for a gRPC join error
	// message rather than waiting for a full Helm timeout.
	workerHelmTimeout = 2 * time.Minute
)

// DeployWorker orchestrates the full deployment of the worker gRPC stream pod on OpenShift.
// It loads the Helm chart from the embedded assets, prepares the chart values using the
// provided gateway address and authentication token, and installs or upgrades the Helm
// release in the worker namespace.
func DeployWorker(ctx context.Context, opts workertypes.OpenshiftWorkerOptions) error {
	namespace := catalogns.Get()
	logger.Infof("Deploying worker grpc stream to OpenShift in namespace '%s'\n", namespace)

	tp := templates.NewEmbedTemplateProvider(&assets.WorkerFS, "")

	// Step 1: Load the Chart from assets/worker/openshift
	chartData, err := helmutils.LoadChart(ctx, tp, workerconstants.WorkerAppTemplate)
	if err != nil {
		return err
	}

	// Step 2: Prepare values with argument parameters
	values, err := prepareValues(tp, opts)
	if err != nil {
		return err
	}

	rt, err := runtime.CreateRuntime(runtimetypes.RuntimeTypeOpenShift, namespace)
	if err != nil {
		return fmt.Errorf("failed to init runtime: %w", err)
	}

	if err := deployWorkerHelm(ctx, chartData, values, namespace, rt); err != nil {
		return err
	}

	// Deploy model prerequisites to ai-services-models namespace
	modelsHelm := helm.NewLocalHelmManager(catalogconstants.CatalogModelsNamespace)
	if err := openshiftutils.DeployPrerequisites(ctx, modelsHelm); err != nil {
		return fmt.Errorf("failed to deploy model prerequisites to %s: %w", catalogconstants.CatalogModelsNamespace, err)
	}

	return nil
}

// prepareValues builds the Helm values map for the worker chart.
// It generates the argument parameters from the gateway address and token,
// then merges them with the chart's default values via the template provider.
//
// A remote worker also gets its Caddy pod and Route, whose host the cluster assigns and the
// worker reads back at registration. The co-located local worker has no Caddy.
func prepareValues(tp templates.Template, opts workertypes.OpenshiftWorkerOptions) (map[string]any, error) {
	// Generate argument parameters
	argParams := map[string]string{
		workerconstants.ArgParamWorkerToken:       opts.Token,
		workerconstants.ArgParamWorkerGatewayAddr: opts.GatewayAddr,
	}

	// Only set caddy.enabled when true. CLI overrides are strings and the chart tests it with
	// `{{- if .Values.caddy.enabled }}`, where the string "false" is truthy; leaving it unset
	// keeps the bool default (false) from values.yaml for the co-located local worker.
	if opts.CaddyEnabled {
		argParams[workerconstants.ArgParamCaddyEnabled] = "true"
	}

	if opts.Address != "" {
		argParams[workerconstants.ArgParamWorkerAddress] = opts.Address
	}

	// Load values from chart with overrides
	values, err := tp.LoadValues(workerconstants.WorkerAppTemplate, nil, argParams)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare values: %w", err)
	}

	values["hostAliases"] = opts.HostAliases

	return values, nil
}

// deployWorkerHelm installs or upgrades the worker Helm release in the given namespace.
// It creates a namespaced Helm client, performs an install-or-upgrade operation with the
// provided chart and values, and enforces a timeout of helmTimeout.
func deployWorkerHelm(ctx context.Context, chartData chart.Charter, values map[string]any, namespace string, rt runtime.Runtime) error {
	s := spinner.New("Deploying worker to OpenShift...")

	s.Start(ctx)

	// Create Helm client for the worker namespace
	helmClient, err := helm.NewHelm(namespace)
	if err != nil {
		s.Fail("failed to create Helm client")

		return fmt.Errorf("failed to create Helm client: %w", err)
	}

	if err := helmClient.InstallOrUpgrade(ctx, workerconstants.WorkerHelmReleaseName, chartData, values, workerHelmTimeout); err != nil {
		s.Fail("failed to deploy worker")

		// Verifying worker pod logs for the error message from 'grpcstream' cmd
		if workerErr := checkAndUninstallOnWorkerErr(ctx, rt, namespace); workerErr != nil {
			return workerErr
		}

		return fmt.Errorf("failed to deploy worker: %w", err)
	}

	// Verifying worker pod logs for the error message from 'grpcstream' cmd
	if workerErr := checkAndUninstallOnWorkerErr(ctx, rt, namespace); workerErr != nil {
		s.Fail("worker failed to join")

		return workerErr
	}

	s.Stop("Worker deployed successfully")

	return nil
}

// checkAndUninstallOnWorkerErr checks the worker container logs for a gRPC join
// error. If a join error is found, it uninstalls the Helm release before
// returning the error so the namespace is left clean for a retry.
func checkAndUninstallOnWorkerErr(ctx context.Context, rt runtime.Runtime, namespace string) error {
	if workerErr := deployutils.CheckWorkerContainerLogs(ctx, rt); workerErr != nil {
		uninstallErr := workeropenshift.PerformCleanup(ctx, rt, namespace, false)
		if uninstallErr != nil {
			logger.ErrorfCtx(ctx, "failed to delete '%s' release: %v\n", workerconstants.WorkerHelmReleaseName, uninstallErr)
		}

		return workerErr
	}

	return nil
}
