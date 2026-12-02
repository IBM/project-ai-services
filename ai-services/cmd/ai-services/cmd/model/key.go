package model

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	cliUtils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
)

const modelFlag = "model"

func newKeyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "key",
		Short: "Manage model keys",
		Long:  `Manage the virtual keys used to call a model through the LiteLLM gateway.`,
		Args:  cobra.MaximumNArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	cmd.AddCommand(newKeyGenerateCmd())

	return cmd
}

func newKeyGenerateCmd() *cobra.Command {
	var modelName string

	cmd := &cobra.Command{
		Use:   "generate",
		Short: "Generate a public key for a model",
		Long: `Generates a public LiteLLM virtual key for a model, covering all its active deployments.

Only one public key exists per model. Running the command again for the same model
revokes the previous key and prints a new one. The key is printed once, is never
logged, and cannot be retrieved later.`,
		Example: `  # Generate a key for a model
  ai-services model key generate --model ibm-granite/granite-3.3-8b-instruct

  # Capture the key in a variable
  KEY=$(ai-services model key generate --model ibm-granite/granite-3.3-8b-instruct)`,
		Args: cobra.MaximumNArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Once flags are validated, silence usage for any *later* internal errors.
			cmd.SilenceUsage = true

			return runKeyGenerate(cmd.Context(), cmd.OutOrStdout(), modelName)
		},
	}

	cmd.Flags().StringVar(&modelName, modelFlag, "", "Model name (as shown by 'ai-services model ps') (required)")
	_ = cmd.MarkFlagRequired(modelFlag)

	return cmd
}

func runKeyGenerate(ctx context.Context, out io.Writer, name string) error {
	modelClient, err := catalogClient.NewModelClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create model client: %w", err)
	}

	item, err := cliUtils.GetModelByName(ctx, modelClient, name)
	if err != nil {
		return err
	}

	resp, err := modelClient.GenerateModelKey(ctx, item.ID)
	if err != nil {
		return fmt.Errorf("failed to generate key: %w", err)
	}

	// The key is written to stdout only (never through the logger) so it can be captured by scripts.
	_, err = fmt.Fprintln(out, resp.Key)

	return err
}
