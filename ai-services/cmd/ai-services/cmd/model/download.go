package model

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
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
	cmd.Flags().BoolVar(&vars.DisableXet, "disable-xet", vars.DisableXet, "Disable the Xet download backend, which is faster but needs a lot of free memory. Use it if the download is killed for running out of memory")
	cmd.Flags().StringVar(&vars.ToolImage, "tool-image", vars.ToolImage, "Tool container image used for downloading the model (for development purposes only)")
	_ = cmd.Flags().MarkHidden("tool-image")

	return cmd
}

func runDownload(ctx context.Context, modelID, dir string) error {
	// NewCatalogSource uses the catalog API and falls back to the embedded
	// local catalog when the user is not logged in.
	source, err := catalogClient.NewCatalogSource(ctx)
	if err != nil {
		return err
	}

	entries, err := source.ListCatalogModels(ctx, "")
	if err != nil {
		return fmt.Errorf("failed to list catalog models: %w", err)
	}

	entry, err := helpers.FindDownloadableModel(entries, modelID)
	if err != nil {
		return err
	}

	if err := helpers.DownloadModelContainer(ctx, entry.ID, dir); err != nil {
		return fmt.Errorf("failed to download model %s: %w", entry.ID, helpers.WithXetHint(err))
	}

	logger.Infof("Successfully downloaded model '%s' to '%s'\n", entry.ID, dir)

	return nil
}
