package image

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/project-ai-services/ai-services/internal/pkg/image"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/podman"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

var pullAll bool

var pullCmd = &cobra.Command{
	Use:   "pull",
	Short: "Pulls all container images for a given application template, or for all templates with --all",
	Long: `Pulls the container images required by an application template.

Use --template to pull the images of a single template, or --all to pull the images of
every template in the catalog in one shot, so that any of them can be deployed later
(for example from the Catalog UI) without pre-staging images.
When logged in to a catalog server, custom bundle templates are included with --all.`,
	Example: `  # Pull images for a specific service
  ai-services application image pull --template chat --runtime podman

  # Pull images for every template in the catalog
  ai-services application image pull --all --runtime podman`,
	Args: cobra.MaximumNArgs(0),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := validatePullFlags(); err != nil {
			return err
		}

		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		return pull(cmd.Context(), templateName, pullAll)
	},
}

func init() {
	pullCmd.Flags().BoolVar(&pullAll, "all", false, "Pull the images of all templates in the catalog (cannot be combined with --template)")
}

// validatePullFlags ensures exactly one of --template and --all is provided.
func validatePullFlags() error {
	if pullAll && templateName != "" {
		return fmt.Errorf("flags --template and --all cannot be used together")
	}

	if !pullAll && templateName == "" {
		return fmt.Errorf("either --template or --all must be provided")
	}

	return nil
}

func pull(ctx context.Context, template string, all bool) error {
	if vars.RuntimeFactory.GetRuntimeType() != types.RuntimeTypePodman {
		logger.Warningln("Not supported for openshift runtime")

		return nil
	}

	if all {
		return pullAllCatalogImages(ctx)
	}

	return pullCatalogImages(ctx, template)
}

// pullAllCatalogImages pulls the container images of every template in the catalog.
func pullAllCatalogImages(ctx context.Context) error {
	images, err := getAllCatalogImages(ctx)
	if err != nil {
		return err
	}

	return pullImages(ctx, images, "all templates")
}

// pullCatalogImages pulls container images for services or architectures from the catalog.
func pullCatalogImages(ctx context.Context, templateID string) error {
	images, err := getCatalogImages(ctx, templateID)
	if err != nil {
		return err
	}

	return pullImages(ctx, images, fmt.Sprintf("template '%s'", templateID))
}

// pullImages pulls the given images; scope describes what they belong to, for log messages.
func pullImages(ctx context.Context, images []string, scope string) error {
	if len(images) == 0 {
		logger.Infoln("No images to pull")

		return nil
	}

	// Pull all images
	logger.Infof("Downloading %d images for %s...\n", len(images), scope)
	runtimeClient, err := podman.NewPodmanClient()
	if err != nil {
		return fmt.Errorf("failed to connect to podman: %w", err)
	}

	// Use shared helper function with retry logic
	if err := image.PullImageFromRegistry(ctx, runtimeClient, images); err != nil {
		return err
	}

	logger.Infof("Successfully pulled all images for %s\n", scope)

	return nil
}
