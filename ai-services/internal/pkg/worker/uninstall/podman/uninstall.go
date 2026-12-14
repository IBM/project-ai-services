package podman

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/project-ai-services/ai-services/assets"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/config"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	podmanutils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	workerutils "github.com/project-ai-services/ai-services/internal/pkg/worker/uninstall/utils"
)

// Uninstall removes all worker components deployed by `worker join`.
func Uninstall(ctx context.Context, opts workerutils.UninstallOptions) error {
	rt, err := runtime.CreateRuntime(opts.RuntimeType, "")
	if err != nil {
		return fmt.Errorf("worker uninstall: init runtime: %w", err)
	}

	pods, err := getWorkerPodList(ctx, rt)
	if err != nil {
		return fmt.Errorf("worker uninstall: list pods: %w", err)
	}

	if len(pods) == 0 {
		logger.InfolnCtx(ctx, "No worker pods found — nothing to uninstall.")

		// No pods to uninstall, but secrets and volumes may still be left over, e.g. when the
		// worker deploy failed before the worker pods were created.
		return cleanupTemplateResources(ctx, rt, opts.SkipCleanup)
	}

	logger.Warningln("Ensure no application pods are running on this worker before uninstalling, as they will become unreachable and will need to be deleted manually.")

	if ok, err := podmanutils.ConfirmUninstall(ctx, pods, opts.AutoYes); err != nil || !ok {
		return err
	}

	if err := PerformCleanup(ctx, rt, pods, opts.SkipCleanup); err != nil {
		return err
	}

	// Remove local credentials
	if err := config.Delete(); err != nil {
		logger.Warningf("Failed to remove local catalog credentials: %v\n", err)
	}

	return nil
}

// ─── internal ─────────────────────────────────────────────────────────────────

// cleanupTemplateResources removes the secrets and volumes declared by the worker pod templates.
// It is used when no worker pods exist, so the resources cannot be discovered from pod labels.
// Resources marked skip-cleanup are kept when skipCleanup is set.
func cleanupTemplateResources(ctx context.Context, rt runtime.Runtime, skipCleanup bool) error {
	tp := templates.NewEmbedTemplateProvider(&assets.WorkerFS, "")

	pods, err := podmanutils.LoadTemplatePods(tp, workerconstants.WorkerAppTemplate, workerconstants.WorkerAppName)
	if err != nil {
		return err
	}

	// The shared catalog auth secret carries no pod label, so the templates don't list it.
	// It is rebuilt on every deploy, so it is always removed, even with --skip-cleanup.
	return podmanutils.DeleteSecretsAndVolumes(ctx, rt, pods, []string{constants.CatalogAuthSecret}, skipCleanup)
}

// PerformCleanup removes a Podman-based worker deployment by deleting its pods, secrets,
// volumes, and on-disk data directory. Resources that were preserved by a previous
// --skip-cleanup run are also reconciled according to the current skipCleanup flag.
//
// Parameters:
//   - ctx:         context used for logging and cancellation propagation.
//   - rt:          runtime client used to delete Podman resources (pods, secrets, volumes).
//   - pods:        list of running pods belonging to the worker deployment.
//   - skipCleanup: when true, secrets and volumes tagged for deferred deletion are left intact;
//     when false, those previously skipped resources are also removed.
//
// Returns an error if any deletion step (pods, secrets, volumes, or data directory) fails.
func PerformCleanup(ctx context.Context, rt runtime.Runtime, pods []types.Pod, skipCleanup bool) error {
	logger.InfolnCtx(ctx, "Proceeding with deletion...")

	var baseDir string

	config, _, err := podmanutils.GetPodConfig(ctx, rt, workerconstants.WorkerPodLabel)
	if err != nil {
		logger.WarningfCtx(ctx, "Failed to retrieve BaseDir from worker pod: %v. Using default BaseDir.\n", err)
		baseDir = utils.GetBaseDir()
	} else if config.BaseDir == "" {
		logger.WarningfCtx(ctx, "Failed to retrieve BaseDir from worker pod: env var not set. Using default BaseDir.\n")
		baseDir = utils.GetBaseDir()
	} else {
		baseDir = config.BaseDir
	}

	logger.InfofCtx(ctx, "Using base directory for cleanup: %s\n", baseDir)

	if err := podmanutils.DeletePods(ctx, rt, pods); err != nil {
		return err
	}

	workerDataPath := filepath.Join(baseDir, workerconstants.WorkerDataSubDir)
	if err := podmanutils.RemoveDataDir(ctx, workerDataPath); err != nil {
		return err
	}

	// Delete models data
	modelsDataPath := filepath.Join(baseDir, "models")
	if err := podmanutils.RemoveDataDir(ctx, modelsDataPath); err != nil {
		return err
	}

	// The shared catalog auth secret is created at deploy time and carries no pod label. It is
	// rebuilt on every deploy, so it is always removed, even with --skip-cleanup.
	if err := podmanutils.DeleteSecretsAndVolumes(ctx, rt, pods, []string{constants.CatalogAuthSecret}, skipCleanup); err != nil {
		return err
	}

	logger.InfolnCtx(ctx, "Worker service removed successfully")

	return nil
}

func getWorkerPodList(ctx context.Context, rt runtime.Runtime) ([]types.Pod, error) {
	labels := []string{workerconstants.WorkerProxyLabel, workerconstants.WorkerPodLabel}

	var podList []types.Pod
	for _, label := range labels {
		pods, err := rt.ListPods(ctx, map[string][]string{"label": {label}})
		if err != nil {
			return nil, err
		}

		podList = append(podList, pods...)
	}

	return podList, nil
}
