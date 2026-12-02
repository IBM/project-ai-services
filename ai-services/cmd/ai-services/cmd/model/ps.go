package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/models"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	cliUtils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

type psOptions struct {
	name           string
	componentType  string
	deploymentType string
	provider       string
	status         string
	output         string
}

func (o psOptions) wide() bool {
	return strings.ToLower(o.output) == "wide"
}

func newPsCmd() *cobra.Command {
	var opts psOptions

	cmd := &cobra.Command{
		Use:   "ps [name]",
		Short: "Lists all or specified model(s) with their runtime status",
		Long: `Retrieves the process and pod status of all models (local and remote) if no name is provided.
Lists the status of a specific model if the name is provided.

Remote models have no pods, so their worker, runtime, namespace and pod columns are shown as '-'.

Arguments:
  [name] : Model name (optional)`,
		Example: `  # List all models
  ai-services model ps

  # List a specific model
  ai-services model ps granite-llm

  # List only local LLM models
  ai-services model ps --type llm --deployment-type local

  # List only running local models with wide output
  ai-services model ps --status Running -o wide`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Once precheck passes, silence usage for any *later* internal errors.
			cmd.SilenceUsage = true

			if len(args) > 0 {
				opts.name = args[0]
			}

			return runPs(cmd.Context(), opts)
		},
	}

	cmd.Flags().StringVarP(&opts.componentType, "type", "t", "", "Filter by model role: llm, embedding, reranker")
	cmd.Flags().StringVar(&opts.deploymentType, "deployment-type", "", "Filter by kind: local, remote")
	cmd.Flags().StringVarP(&opts.provider, "provider", "p", "", "Filter by provider: vllm-spyre, vllm-cpu, watsonx, hosted_vllm")
	cmd.Flags().StringVar(&opts.status, "status", "", "Filter by status: Running, Deploying, Error (local); connected, offline (remote)")
	cmd.Flags().StringVarP(&opts.output, "output", "o", "", "Output format (e.g., wide)")

	return cmd
}

func runPs(ctx context.Context, opts psOptions) error {
	modelClient, err := catalogClient.NewModelClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create model client: %w", err)
	}

	filters := catalogClient.ListModelsParams{
		ComponentType:  opts.componentType,
		DeploymentType: opts.deploymentType,
	}
	if opts.status != "" {
		filters.Statuses = []string{opts.status}
	}
	if opts.provider != "" {
		filters.ProviderIDs = []string{opts.provider}
	}

	items, err := cliUtils.FetchModels(ctx, modelClient, opts.name, filters)
	if err != nil {
		return err
	}

	if len(items) == 0 {
		logger.Warningln("No Model found")

		return nil
	}

	// A failure on one model (e.g. an unreachable worker) must not hide the status of the others,
	// so the rows are collected first and the errors are returned once the table is printed.
	rows, fetchErr := fetchModelPSRows(ctx, items, opts.wide(), modelClient.GetModelPS)

	if len(rows) > 0 {
		printer := utils.NewTableWriter()
		cliUtils.SetPSTableHeaders(printer, "MODEL NAME", opts.wide())

		for _, row := range rows {
			printer.AppendRow(row...)
		}

		printer.CloseTableWriter()
	}

	return fetchErr
}

// fetchModelPSRows fetches the PS status of every item and returns the table rows of the models
// that succeeded. Failures do not stop the loop; they are aggregated into the returned error.
func fetchModelPSRows(
	ctx context.Context,
	items []catalogClient.Model,
	outputWide bool,
	getPS func(ctx context.Context, id string) (*models.ModelPSResponse, error),
) ([][]string, error) {
	var (
		rows [][]string
		errs []error
	)

	for _, item := range items {
		psResp, err := getPS(ctx, item.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("failed to fetch model '%s': %w", item.Name, err))

			continue
		}

		rows = append(rows, buildModelPSRows(psResp, outputWide)...)
	}

	return rows, errors.Join(errs...)
}

// buildModelPSRows builds the table rows of a model, one per pod. A model without pods
// (remote, or a local model that is not deployed yet) gets a single row with '-' placeholders
// and the model's own status.
func buildModelPSRows(ps *models.ModelPSResponse, outputWide bool) [][]string {
	return cliUtils.BuildPSRows(ps.Name, ps.WorkerName, ps.Namespace, ps.RuntimeType, ps.Status, ps.Pods, outputWide)
}
