package application

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	appTypes "github.com/project-ai-services/ai-services/internal/pkg/application/types"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	appFlags "github.com/project-ai-services/ai-services/internal/pkg/cli/constants/application"
	cliUtils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

var output string

func isOutputWide() bool {
	return strings.ToLower(output) == "wide"
}

var psCmd = &cobra.Command{
	Use:   "ps [name]",
	Short: "Lists all or specified running application(s)",
	Long: `Retrieves information about all the running applications if no name is provided
Lists information about a specific application if the name is provided

Arguments:
  [name] : Application name (required)
`,
	Example: `  # List all running applications
  ai-services application ps

  # List a specific application
  ai-services application ps myapp

  # List applications with wide output format
  ai-services application ps --output wide`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		ctx := cmd.Context()

		var applicationName string
		if len(args) > 0 {
			applicationName = args[0]
		}

		opts := appTypes.ListOptions{
			ApplicationName: applicationName,
			OutputWide:      isOutputWide(),
		}

		return renderApplicationPS(ctx, opts)
	},
}

func init() {
	initPsCommonFlags()
}

func initPsCommonFlags() {
	psCmd.Flags().StringVarP(
		&output,
		appFlags.Ps.Output,
		"o",
		"",
		"Output format (e.g., wide)",
	)
}

// renderApplicationPS retrieves and processes the PS information for multiple application IDs.
// It fetches the process status for each application using the catalog API and prints the results in tabular format.
func renderApplicationPS(ctx context.Context, opts appTypes.ListOptions) error {
	appClient, err := catalogClient.NewApplicationClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create application client: %w", err)
	}

	applicationList, err := cliUtils.FetchApplications(ctx, appClient, opts.ApplicationName)
	if err != nil {
		return err
	}

	if len(applicationList) == 0 {
		logger.Warningln("No Application found")

		return nil
	}

	// Create table writer
	printer := utils.NewTableWriter()
	defer printer.CloseTableWriter()

	// Set table headers and collapse indices based on output format
	cliUtils.SetApplicationPSTableHeaders(printer, opts.OutputWide)

	// Process each application ID
	for _, app := range applicationList {
		// Get PS information for the application
		psResp, err := appClient.GetApplicationPS(ctx, app.ID)
		if err != nil {
			return fmt.Errorf("failed to fetch application: %w", err)
		}

		pods := append(psResp.Services, psResp.Components...)
		// BuildPSRows returns one row per pod, in order, or a single placeholder row when there are none.
		for i, row := range cliUtils.BuildPSRows(psResp.Name, psResp.WorkerName, psResp.Namespace, psResp.RuntimeType, "", pods, opts.OutputWide) {
			instanceName := "-"
			if i < len(pods) && pods[i].InstanceName != "" {
				instanceName = pods[i].InstanceName
			}

			printer.AppendRow(cliUtils.WithInstanceName(row, instanceName, opts.OutputWide)...)
		}

		// Remote models (watsonx, remote vLLM) run outside the cluster, so they have no worker, runtime or
		// namespace, and no pod: the pod column reads "(remote)". One row each, with the model's name as
		// its instance and its own status.
		for _, m := range psResp.RemoteModels {
			pod := catalogTypes.Pod{PodName: "(remote)", Status: catalogTypes.Status(m.Status)}
			row := cliUtils.BuildPodRowFromAPI(psResp.Name, "", "", "", pod, opts.OutputWide)
			printer.AppendRow(cliUtils.WithInstanceName(row, m.Name, opts.OutputWide)...)
		}
	}

	return nil
}
