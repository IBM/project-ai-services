package podman

import (
	"context"
	"fmt"
	"path/filepath"

	clicommon "github.com/project-ai-services/ai-services/internal/pkg/catalog/cli/common"
	cliutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/cli/uninstall/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/config"
	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	catalogUtils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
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
		// No pods to uninstall, but a stale registry auth secret and its volume may still be
		// left over from a previous install. Remove them so a reinstall starts with a clean state.
		if err := podmanutils.DeleteSecrets(ctx, rt, []string{constants.PodmanAuthSecret}); err != nil {
			return err
		}

		return podmanutils.DeleteVolumes(ctx, rt, []string{constants.PodmanAuthSecret})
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

	secretsToDelete, secretsToSkip := podmanutils.FetchSecretsToDelete(pods)
	// The local worker's shared catalog auth secret carries no pod label. It is rebuilt on every
	// deploy, so it is always removed, even with --skip-cleanup.
	secretsToDelete = append(secretsToDelete, constants.CatalogAuthSecret)
	// The registry auth secret is re-created from the host's auth.json on every configure.
	// It must never be preserved, otherwise a reinstall would reuse stale credentials.
	secretsToDelete = append(secretsToDelete, constants.PodmanAuthSecret)

	volumesToDelete, volumesToSkip := podmanutils.FetchVolumesToDelete(pods)
	// The volume backing the registry auth secret is rebuilt from it on every configure, so it
	// is always removed too, even with --skip-cleanup.
	volumesToDelete = append(volumesToDelete, constants.PodmanAuthSecret)

	// Delete catalog pods
	if err := podmanutils.DeletePods(ctx, rt, pods); err != nil {
		return err
	}

	// Delete catalog secrets
	if err := podmanutils.DeleteSecrets(ctx, rt, secretsToDelete); err != nil {
		return err
	}

	// Delete volumes (only those without skip-cleanup label)
	if err := podmanutils.DeleteVolumes(ctx, rt, volumesToDelete); err != nil {
		return err
	}

	// Delete models data
	modelsDataPath := filepath.Join(baseDir, "models")
	if err := podmanutils.RemoveDataDir(ctx, modelsDataPath); err != nil {
		return err
	}

	// Delete skip-cleanup resources (secrets and volumes preserved when --skip-cleanup is set)
	if err := podmanutils.CleanupSkippedResources(ctx, rt, secretsToSkip, volumesToSkip, skipCleanup); err != nil {
		return err
	}

	logger.Infoln("Catalog service removed successfully")

	return nil
}
