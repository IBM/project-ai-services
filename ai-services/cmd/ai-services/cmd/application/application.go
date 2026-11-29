package application

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/project-ai-services/ai-services/cmd/ai-services/cmd/application/image"
	"github.com/project-ai-services/ai-services/cmd/ai-services/cmd/application/model"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	cliUtils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	runtimeTypes "github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

// ApplicationCmd represents the application command.
var ApplicationCmd = &cobra.Command{
	Use:   "application",
	Short: "Deploy and monitor the applications",
	Long:  `The application command helps you deploy and monitor the applications`,
	// Sub-commands that need the runtime up-front (templates, image, model) register and
	// enforce their own --runtime flag. Sub-commands that operate on an existing application
	// (start, stop, logs, backup, restore) call resolveRuntimeForApp in RunE.
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true

		return nil
	},
}

func init() {
	ApplicationCmd.AddCommand(templatesCmd)
	ApplicationCmd.AddCommand(createCmd)
	ApplicationCmd.AddCommand(psCmd)
	ApplicationCmd.AddCommand(deleteCmd)
	ApplicationCmd.AddCommand(image.ImageCmd)
	ApplicationCmd.AddCommand(stopCmd)
	ApplicationCmd.AddCommand(startCmd)
	ApplicationCmd.AddCommand(infoCmd)
	ApplicationCmd.AddCommand(logsCmd)
	ApplicationCmd.AddCommand(model.ModelCmd)
	ApplicationCmd.AddCommand(restoreCmd)
	ApplicationCmd.AddCommand(backupCmd)

	ApplicationCmd.PersistentFlags().StringVar(&vars.ToolImage, "tool-image", vars.ToolImage, "Tool image to use for downloading the model(only for the development purpose)")
	_ = ApplicationCmd.PersistentFlags().MarkHidden("tool-image")
}

// resolveRuntimeForApp returns the RuntimeType to use for an operation on an
// existing application.
//
// It queries the catalog for the named application and reads the runtime type
// from its Worker record.
func resolveRuntimeForApp(ctx context.Context, appName string) (runtimeTypes.RuntimeType, error) {
	appClient, err := catalogClient.NewApplicationClient(ctx)
	if err != nil {
		return "", fmt.Errorf("catalog is unavailable (%w)", err)
	}

	app, err := cliUtils.GetAppByName(ctx, appClient, appName)
	if err != nil {
		return "", fmt.Errorf("application %q not found in catalog (%w)", appName, err)
	}

	fullApp, err := appClient.GetApplication(ctx, app.ID)
	if err != nil {
		return "", fmt.Errorf("could not fetch application details (%w)", err)
	}

	if fullApp.Worker != nil && fullApp.Worker.RuntimeType != "" {
		rt := runtimeTypes.RuntimeType(fullApp.Worker.RuntimeType)
		// Initialise vars.RuntimeFactory so any downstream code that reads it
		// (e.g. backup and restore) sees a consistent value.
		vars.RuntimeFactory = runtime.NewRuntimeFactory(rt)

		return rt, nil
	}

	return "", fmt.Errorf("could not determine runtime for application %q: Worker record missing or has no runtime_type", appName)
}
