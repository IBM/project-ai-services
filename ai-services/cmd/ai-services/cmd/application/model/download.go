package model

import (
	"context"
	"fmt"

	"github.com/project-ai-services/ai-services/internal/pkg/cli/helpers"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	"github.com/spf13/cobra"
)

var (
	modelDirectory string
	downloadAll    bool
)

var downloadCmd = &cobra.Command{
	Use:   "download",
	Short: "Download models for a given application template, or for all templates with --all",
	Long: `Download all required models for a specific application template to the local system.

Use --template to download the models of a single template, or --all to download the models
of every template in the catalog in one shot, so that any of them can be deployed later
(for example from the Catalog UI) without pre-staging models.
When logged in to a catalog server, custom bundle templates are included with --all.

Note:
  - Supports only podman runtime
  - Models are downloaded to the default models directory unless --dir is specified
  - Use 'ai-services application model list' to see available models for a template`,
	Example: `  # Download models for Digital Assistant
	 ai-services application model download --template rag --runtime podman

	 # Download models for a specific service
	 ai-services application model download --template chat --runtime podman

	 # Download models for every template in the catalog
	 ai-services application model download --all --runtime podman

	 # Download models to a custom directory
	 ai-services application model download --template chat --dir /path/to/models --runtime podman`,
	Args: cobra.MaximumNArgs(0),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := validateDownloadFlags(); err != nil {
			return err
		}

		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		return download(cmd)
	},
}

// validateDownloadFlags ensures exactly one of --template and --all is provided.
func validateDownloadFlags() error {
	if downloadAll && templateName != "" {
		return fmt.Errorf("flags --template and --all cannot be used together")
	}

	if !downloadAll && templateName == "" {
		return fmt.Errorf("either --template or --all must be provided")
	}

	return nil
}

func init() {
	downloadCmd.Flags().StringVarP(&templateName, "template", "t", "", "Application template name (Required, unless --all is set)")
	downloadCmd.Flags().BoolVar(&downloadAll, "all", false, "Download the models of all templates in the catalog (cannot be combined with --template)")
	downloadCmd.Flags().StringVar(&vars.ToolImage, "tool-image", vars.ToolImage, "Tool container image used for downloading the model (for development purposes only)")
	_ = downloadCmd.Flags().MarkHidden("tool-image")
	downloadCmd.Flags().StringVar(&modelDirectory, "dir", utils.GetModelsPath(), "Directory to download the model files")
	downloadCmd.Flags().BoolVar(&vars.DisableXet, "disable-xet", vars.DisableXet, "Disable the Xet download backend, which is faster but needs a lot of free memory. Use it if the download is killed for running out of memory")
}

func download(cmd *cobra.Command) error {
	ctx := cmd.Context()

	if vars.RuntimeFactory.GetRuntimeType() != types.RuntimeTypePodman {
		logger.Warningln("Not supported for openshift runtime")

		return nil
	}

	if downloadAll {
		return downloadAllCatalogModels(ctx)
	}

	return downloadCatalogModels(ctx, templateName)
}

// downloadAllCatalogModels downloads the models of every template in the catalog.
func downloadAllCatalogModels(ctx context.Context) error {
	models, err := getAllCatalogModels(ctx)
	if err != nil {
		return err
	}

	return downloadModels(ctx, models, "all templates")
}

// downloadCatalogModels downloads models for services or architectures from the catalog.
func downloadCatalogModels(ctx context.Context, templateID string) error {
	models, err := getCatalogModels(ctx, templateID)
	if err != nil {
		return err
	}

	return downloadModels(ctx, models, fmt.Sprintf("template '%s'", templateID))
}

// downloadModels downloads the given models; scope describes what they belong to, for log messages.
func downloadModels(ctx context.Context, models []string, scope string) error {
	if len(models) == 0 {
		logger.Infoln("No models to download")

		return nil
	}

	// Download all models
	logger.Infof("Downloading %d models for %s...\n", len(models), scope)

	for _, model := range models {
		logger.Infof("Downloading model: %s\n", model)

		if err := helpers.DownloadModelContainer(ctx, model, modelDirectory); err != nil {
			return fmt.Errorf("failed to download model %s: %w", model, helpers.WithXetHint(err))
		}
	}

	logger.Infof("Successfully downloaded all models for %s\n", scope)

	return nil
}
