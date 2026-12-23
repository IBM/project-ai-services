package image

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List container images for a given application template",
	Long:  ``,
	Example: `  # List images for Digital Assistant
  ai-services application image list --template rag --runtime podman

  # List images for a specific service
  ai-services application image list --template chat --runtime podman`,
	Args: cobra.MaximumNArgs(0),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireTemplate(); err != nil {
			return err
		}

		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		return list(cmd.Context(), templateName)
	},
}

func list(ctx context.Context, templateName string) error {
	if vars.RuntimeFactory.GetRuntimeType() != types.RuntimeTypePodman {
		logger.Warningln("Not supported for openshift runtime")

		return nil
	}

	return listCatalogImages(ctx, templateName)
}

// listCatalogImages lists container images for services or architectures from the catalog.
func listCatalogImages(ctx context.Context, templateID string) error {
	images, err := getCatalogImages(ctx, templateID)
	if err != nil {
		return err
	}

	if len(images) == 0 {
		logger.Infoln("No images found")

		return nil
	}

	logger.Infof("Container images for template '%s':\n", templateID)
	for _, img := range images {
		logger.Infof("- %s\n", img)
	}

	return nil
}
