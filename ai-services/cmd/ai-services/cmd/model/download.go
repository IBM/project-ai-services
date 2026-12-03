package model

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/helpers"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

func newDownloadCmd() *cobra.Command {
	var modelDir string

	cmd := &cobra.Command{
		Use:   "download [model]",
		Short: "Download a catalog model",
		Long: `Downloads the weights of a catalog model that can be deployed locally to the local system.

Arguments:
  [model] : Catalog model identifier, e.g. ibm-granite/granite-3.3-8b-instruct (required)

Note:
  - Models are downloaded to the default models directory unless --dir is specified
  - The directory must already exist and be writable`,
		Example: `  # Download a model to the default models directory
  ai-services model download ibm-granite/granite-3.3-8b-instruct

  # Download a model to a custom directory
  ai-services model download ibm-granite/granite-3.3-8b-instruct --dir /path/to/models`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Once precheck passes, silence usage for any *later* internal errors.
			cmd.SilenceUsage = true

			return runDownload(cmd.Context(), args[0], modelDir)
		},
	}

	cmd.Flags().StringVar(&modelDir, "dir", utils.GetModelsPath(), "Directory to download the model files")
	cmd.Flags().StringVar(&vars.ToolImage, "tool-image", vars.ToolImage, "Tool container image used for downloading the model (for development purposes only)")
	_ = cmd.Flags().MarkHidden("tool-image")

	return cmd
}

func runDownload(ctx context.Context, modelID, dir string) error {
	modelClient, err := catalogClient.NewModelClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create model client: %w", err)
	}

	entries, err := modelClient.ListCatalogModels(ctx, "")
	if err != nil {
		return fmt.Errorf("failed to list catalog models: %w", err)
	}

	entry, err := findDownloadableModel(entries, modelID)
	if err != nil {
		return err
	}

	if err := helpers.DownloadModel(ctx, entry.ID, dir); err != nil {
		return fmt.Errorf("failed to download model %s: %w", entry.ID, err)
	}

	logger.Infof("Successfully downloaded model '%s' to '%s'\n", entry.ID, dir)

	return nil
}

// findDownloadableModel returns the catalog entry whose ID matches modelID (case-insensitive).
// Only models served by a local provider have weights to download.
func findDownloadableModel(entries []types.ModelCatalogEntry, modelID string) (*types.ModelCatalogEntry, error) {
	for i := range entries {
		if !strings.EqualFold(entries[i].ID, modelID) {
			continue
		}

		for _, p := range entries[i].Providers {
			if p.DeploymentType == constants.DeploymentTypeLocal {
				return &entries[i], nil
			}
		}

		return nil, fmt.Errorf("model '%s' is not served by a local provider and cannot be downloaded", modelID)
	}

	return nil, fmt.Errorf("model '%s' not found in the catalog", modelID)
}
