package application

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/project-ai-services/ai-services/internal/pkg/application"
	appTypes "github.com/project-ai-services/ai-services/internal/pkg/application/types"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogutils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	appFlags "github.com/project-ai-services/ai-services/internal/pkg/cli/constants/application"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
)

var (
	podName           string
	containerNameOrID string
)

var logsCmd = &cobra.Command{
	Use:   "logs [name]",
	Short: "Application pod logs",
	Long: `Displays logs from an application pod

Arguments:
  [name] : Application name (required)`,
	Example: `  # Display logs
  ai-services application logs rag --pod mypod

  # Display logs with explicit runtime
  ai-services application logs rag --pod mypod --runtime podman

  # Display logs from a specific container in a pod
  ai-services application logs rag --pod mypod --container mycontainer

  # Display logs from an OpenShift application
  ai-services application logs rag --pod mypod --runtime openshift`,
	Args: cobra.ExactArgs(1),
	PreRunE: func(cmd *cobra.Command, args []string) error {
		if podName == "" {
			return fmt.Errorf("pod name must be specified using --pod flag")
		}

		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		// fetch application name
		applicationName := args[0]

		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		ctx := cmd.Context()

		// Resolve runtime and namespace from the catalog Worker record.
		rt, err := resolveRuntimeForApp(ctx, applicationName, runtimeType)
		if err != nil {
			return err
		}

		appClient, err := catalogClient.NewApplicationClient(ctx)
		if err != nil {
			return fmt.Errorf("failed to create application client: %w", err)
		}
		app, err := utils.GetAppByName(ctx, appClient, applicationName)
		if err != nil {
			return err
		}
		appID, err := uuid.Parse(app.ID)
		if err != nil {
			return fmt.Errorf("invalid application ID %q: %w", app.ID, err)
		}
		namespace := catalogutils.AppNamespace(appID)

		factory := application.NewFactory(rt)
		appInst, err := factory.Create(namespace)
		if err != nil {
			return fmt.Errorf("failed to create application instance: %w", err)
		}

		return appInst.Logs(ctx, appTypes.LogsOptions{
			PodName:           podName,
			ContainerNameOrID: containerNameOrID,
		})
	},
}

func init() {
	initLogsCommonFlags()
}

func initLogsCommonFlags() {
	logsCmd.Flags().StringVar(&podName, appFlags.Logs.Pod, "", "Pod name to show logs from (required)")
	logsCmd.Flags().StringVar(&containerNameOrID, appFlags.Logs.Container, "", "Container logs to show logs from (Optional)")
	_ = logsCmd.MarkFlagRequired(appFlags.Logs.Pod)
}
