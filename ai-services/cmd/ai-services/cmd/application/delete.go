package application

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	appFlags "github.com/project-ai-services/ai-services/internal/pkg/cli/constants/application"
	cliUtils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

var (
	skipCleanup   bool
	deleteTimeout time.Duration
)

var deleteCmd = &cobra.Command{
	Use:   "delete [name]",
	Short: "Delete an application",
	Long: `Deletes an application and all associated resources.

Arguments:
  [name] : Application name (required)`,
	Example: `  # Delete an application
  ai-services application delete rag
  `,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		applicationName := args[0]

		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		return deleteApplication(cmd.Context(), applicationName)
	},
}

func init() {
	initDeleteCommonFlags()
	initDeleteOpenShiftFlags()
}

func initDeleteCommonFlags() {
	deleteCmd.Flags().BoolVar(&skipCleanup, appFlags.Delete.SkipCleanup, false, "Skip deleting application data (default=false)")
	deleteCmd.Flags().BoolVarP(&autoYes, appFlags.Delete.AutoYes, "y", false, "Automatically accept all confirmation prompts (default=false)")
}

func initDeleteOpenShiftFlags() {
	deleteCmd.Flags().DurationVar(
		&deleteTimeout,
		appFlags.Delete.Timeout,
		0, // default
		"Timeout for the operation (e.g. 10s, 2m, 1h).\n"+
			"Note: Supported for openshift runtime only.\n",
	)
}

func deleteApplication(ctx context.Context, appName string) error {
	appClient, err := catalogClient.NewApplicationClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create application client: %w", err)
	}
	app, err := cliUtils.GetAppByName(ctx, appClient, appName)
	if err != nil {
		return err
	}
	if app == nil {
		return fmt.Errorf("application not found: %s", appName)
	}

	if !autoYes {
		confirmDelete, err := deleteConfirmation()
		if err != nil {
			return err
		}
		if !confirmDelete {
			logger.Infoln("Deletion cancelled")

			return nil
		}
	}

	deleteParams := catalogClient.DeleteApplicationParams{
		KeepData: skipCleanup,
	}

	// Retry deletion if it fails
	logger.Infof("Deleting application %s...\n", appName)
	err = utils.Retry(ctx, vars.RetryCount, vars.RetryInterval, nil, func() error {
		return appClient.DeleteApplication(ctx, app.ID, &deleteParams)
	})
	if err != nil {
		return fmt.Errorf("failed to delete application after %d retries: %w", vars.RetryCount, err)
	}

	// Poll to verify deletion is complete
	logger.Infof("Waiting for application %s to be deleted...\n", appName)
	if err := waitForApplicationDeletion(ctx, appClient, app.ID); err != nil {
		return fmt.Errorf("failed to verify application deletion: %w", err)
	}

	logger.Infof("Application %s deleted successfully.", appName)

	return nil
}

// waitForApplicationDeletion polls the application status until it's fully deleted.
func waitForApplicationDeletion(ctx context.Context, appClient *catalogClient.ApplicationClient, appID string) error {
	const (
		pollInterval = 5 * time.Second
		maxAttempts  = 12
	)

	timer := time.NewTimer(pollInterval)
	defer timer.Stop()

	for range maxAttempts {
		// Check if application still exists via API
		app, err := appClient.GetApplication(ctx, appID)
		if err != nil {
			// Check if it's an HTTPError with 404 status code
			var httpErr *catalogClient.HTTPError
			if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
				// Application not found (HTTP 404) - successfully deleted
				return nil
			}

			return fmt.Errorf("failed to fetch application: %w", err)
		}

		// If application exists, check its status
		if app != nil {
			logger.Infof("Application status: %s, message: %s\n", app.Status, app.Message)
			// Application still exists, continue polling
		}

		// Wait before next poll, but honour context cancellation
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			timer.Reset(pollInterval)
		}
	}

	return fmt.Errorf("timeout waiting for application deletion after %v", maxAttempts*pollInterval)
}

func deleteConfirmation() (bool, error) {
	confirmActionPrompt := "Are you sure you want to delete the application? "
	confirmDelete, err := utils.ConfirmAction(confirmActionPrompt)
	if err != nil {
		return confirmDelete, fmt.Errorf("failed to take user input: %w", err)
	}

	return confirmDelete, nil
}
