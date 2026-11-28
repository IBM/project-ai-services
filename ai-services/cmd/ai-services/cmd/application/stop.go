package application

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/project-ai-services/ai-services/internal/pkg/application"
	appTypes "github.com/project-ai-services/ai-services/internal/pkg/application/types"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
)

var (
	stopPodNames []string
)

var stopCmd = &cobra.Command{
	Use:   "stop [name]",
	Short: "Stops the running application",
	Long: `Stops a running application by name.

Arguments:
  [name] : Application name (required)

Note:
  - Supported for podman runtime only.
`,
	Example: `  # Stop an application (runtime resolved from worker)
  ai-services application stop rag

  # Stop an application with explicit runtime
  ai-services application stop rag --runtime podman

  # Stop specific pods in an application
  ai-services application stop rag --pod pod1 --pod pod2

  # Stop specific pods using comma-separated list
  ai-services application stop rag --pod pod1,pod2

  # Stop with auto-accept confirmation prompts
  ai-services application stop rag --yes`,
	Args: cobra.ExactArgs(1),
	PreRunE: func(cmd *cobra.Command, args []string) error {
		// stop is only supported for podman runtime.
		if runtimeType != "" && runtimeType != string(types.RuntimeTypePodman) {
			return fmt.Errorf("stop is only supported for podman runtime")
		}

		var err error
		stopPodNames, err = cmd.Flags().GetStringSlice("pod")
		if err != nil {
			return fmt.Errorf("failed to parse --pod flag: %w", err)
		}

		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		applicationName := args[0]

		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		ctx := cmd.Context()

		// Resolve runtime from the application's Worker record in the catalog.
		rt, err := resolveRuntimeForApp(ctx, applicationName, runtimeType)
		if err != nil {
			return err
		}

		// Validate application name using catalog API.
		appClient, err := catalogClient.NewApplicationClient(ctx)
		if err != nil {
			return fmt.Errorf("failed to create application client: %w", err)
		}
		if _, err := utils.GetAppByName(ctx, appClient, applicationName); err != nil {
			return err
		}

		// Create application instance using factory
		factory := application.NewFactory(rt)
		app, err := factory.Create(applicationName)
		if err != nil {
			return fmt.Errorf("failed to create application instance: %w", err)
		}

		opts := appTypes.StopOptions{
			Name:     applicationName,
			PodNames: stopPodNames,
			AutoYes:  autoYes,
		}

		return app.Stop(ctx, opts)
	},
}

func init() {
	stopCmd.Flags().StringSlice("pod", []string{}, "Specific pod name(s) to stop (optional)\nCan be specified multiple times: --pod pod1 --pod pod2\nOr comma-separated: --pod pod1,pod2")
	stopCmd.Flags().BoolVarP(&autoYes, "yes", "y", false, "Automatically accept all confirmation prompts (default=false)")
}
