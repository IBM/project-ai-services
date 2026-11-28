package model

import (
	"context"

	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	"github.com/spf13/cobra"
)

var templateName string

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List models for a given application template",
	Long: `List all available models for a specific application template.
Note:
  - Supports only podman runtime.
  - Use 'ai-services application templates' to see available template names`,
	Example: `  # List models for Digital Assistant
     ai-services application model list --template rag --runtime podman

     # List models for a specific template
	 ai-services application model list --template chat --runtime podman`,
	Args: cobra.MaximumNArgs(0),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		return list(cmd)
	},
}

func init() {
	listCmd.Flags().StringVarP(&templateName, "template", "t", "", "Application template name (Required)")
	_ = listCmd.MarkFlagRequired("template")
}

func list(cmd *cobra.Command) error {
	if vars.RuntimeFactory.GetRuntimeType() != types.RuntimeTypePodman {
		logger.Warningln("Not supported for openshift runtime")

		return nil
	}

	return listCatalogModels(cmd.Context(), templateName)
}

// listCatalogModels lists models for services or architectures from the catalog.
func listCatalogModels(ctx context.Context, templateID string) error {
	models, err := getCatalogModels(ctx, templateID)
	if err != nil {
		return err
	}

	if len(models) == 0 {
		logger.Infoln("No models found")

		return nil
	}

	logger.Infof("Models for template '%s':\n", templateID)
	for _, model := range models {
		logger.Infof("- %s\n", model)
	}

	return nil
}
