package podman

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/project-ai-services/ai-services/assets"
	clicommon "github.com/project-ai-services/ai-services/internal/pkg/catalog/cli/common"
	cliutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/cli/uninstall/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/config"
	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	catalogUtils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/templates"
	podmanutils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/podman"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

// UninstallCatalog removes the catalog service and all associated resources.
func UninstallCatalog(ctx context.Context, opts cliutils.UninstallOptions) error {
	// Initialize runtime
	rt, err := podman.NewPodmanClient()
	if err != nil {
		return fmt.Errorf("failed to initialize podman client: %w", err)
	}

	pods, err := clicommon.GetCatalogPods(ctx, rt)
	if err != nil {
		return err
	}

	if len(pods) == 0 {
		// No pods to uninstall, but secrets and volumes may still be left over, e.g. when
		// configure failed before the catalog pods were created.
		return cleanupSecretsAndVolumes(ctx, rt, nil, opts.SkipCleanup)
	}

	// Warn about potential application staleness
	logger.Warningln("Ensure no applications are running before uninstalling the catalog, as they may go stale when the catalog is uninstalled and will need to be deleted manually")

	// Confirm deletion if not auto-yes
	if confirmed, err := podmanutils.ConfirmUninstall(ctx, pods, opts.AutoYes); !confirmed || err != nil {
		return err
	}

	if err := performCleanup(ctx, rt, pods, opts.SkipCleanup); err != nil {
		return err
	}

	// Remove local credentials
	if err := config.Delete(); err != nil {
		logger.Warningf("Failed to remove local catalog credentials: %v\n", err)
	}

	return nil
}

// cleanupSecretsAndVolumes removes the secrets and volumes referenced by the labels of the
// existing catalog pods and of the catalog pod templates. Resources marked skip-cleanup are kept
// when skipCleanup is set.
//
// Existing pods carry labels that depend on deploy-time values, while the templates cover
// resources of pods that were never created (e.g. when configure failed partway through).
// Duplicate names are removed before deletion.
func cleanupSecretsAndVolumes(ctx context.Context, rt *podman.PodmanClient, existingPods []types.Pod, skipCleanup bool) error {
	tp := templates.NewEmbedTemplateProvider(&assets.CatalogFS, "")

	templatePods, err := podmanutils.LoadTemplatePods(tp, catalogConstants.CatalogAppTemplate, catalogConstants.CatalogAppName)
	if err != nil {
		return err
	}

	allPods := make([]types.Pod, 0, len(existingPods)+len(templatePods))
	allPods = append(allPods, existingPods...)
	allPods = append(allPods, templatePods...)

	// The shared catalog auth secret carries no pod label, so the templates don't list it.
	// It is rebuilt on every deploy, so it is always removed, even with --skip-cleanup.
	return podmanutils.DeleteSecretsAndVolumes(ctx, rt, allPods, []string{constants.CatalogAuthSecret}, skipCleanup)
}

// performCleanup executes all cleanup operations.
func performCleanup(ctx context.Context, rt *podman.PodmanClient, pods []types.Pod, skipCleanup bool) error {
	logger.Infoln("Proceeding with deletion...")

	// Retrieve the BaseDir from the catalog pod configuration
	var baseDir string
	catalogPodLabel := constants.PodComponentKey + "=" + catalogConstants.CatalogComponentValue
	config, _, err := catalogUtils.GetCatalogPodConfig(ctx, rt, catalogPodLabel)
	if err != nil {
		logger.Warningf("Failed to retrieve BaseDir from catalog pod: %v. Using default BaseDir.\n", err)
		baseDir = utils.GetBaseDir()
	} else {
		baseDir = config.BaseDir
	}
	logger.Infof("Using base directory for cleanup: %s\n", baseDir)

	// Delete catalog pods
	if err := podmanutils.DeletePods(ctx, rt, pods); err != nil {
		return err
	}

	// Delete models data
	modelsDataPath := filepath.Join(baseDir, "models")
	if err := podmanutils.RemoveDataDir(ctx, modelsDataPath); err != nil {
		return err
	}

	// Discover and delete secrets and volumes from the existing pods and the templates so all
	// resources are removed even if some or all pods are not present (e.g. when deploy failed
	// partway through).
	if err := cleanupSecretsAndVolumes(ctx, rt, pods, skipCleanup); err != nil {
		return err
	}

	logger.Infoln("Catalog service removed successfully")

	return nil
}
