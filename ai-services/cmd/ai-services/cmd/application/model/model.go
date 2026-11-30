package model

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/spf13/cobra"

	cmdcommon "github.com/project-ai-services/ai-services/cmd/ai-services/cmd/common"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogconfig "github.com/project-ai-services/ai-services/internal/pkg/catalog/config"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

var (
	ModelCmd = &cobra.Command{
		Use:   "model",
		Short: "Manage application models",
		Long: `Manage AI models for application templates.
This command provides subcommands to list and download models required by application templates.`,
		Args: cobra.MaximumNArgs(0),
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if runtimeType == "" {
				return fmt.Errorf("required flag(s) \"runtime\" not set")
			}

			return cmdcommon.InitAndValidateRuntime(runtimeType)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	runtimeType  string
	templateName string
)

func init() {
	ModelCmd.AddCommand(listCmd)
	ModelCmd.AddCommand(downloadCmd)
	cmdcommon.ConfigurePersistentRuntimeFlag(ModelCmd, &runtimeType)
}

// getCatalogModels resolves models for a service or architecture template.
// It first tries the running catalog API; if the user is not logged in it falls
// back to the embedded local CatalogProvider.
// Architecture is tried first, then service — matching the image command behaviour.
// excludeProviders is forwarded to the API as ?exclude_providers= and to the
// local provider's exclude list (e.g. "watsonx" during list/download).
func getCatalogModels(ctx context.Context, templateID string, excludeProviders ...string) ([]string, error) {
	appClient, err := client.NewApplicationClient(ctx)
	if err != nil {
		if !errors.Is(err, catalogconfig.ErrNotLoggedIn) {
			return nil, fmt.Errorf("failed to connect to catalog API: %w", err)
		}
		// No active session — fall back to embedded-only local provider.
		logger.Warningln("Not logged in to catalog server, falling back to local embedded catalog (custom bundle items will not be included)")

		return getCatalogModelsLocal(ctx, templateID, excludeProviders...)
	}

	apiModels, err := appClient.GetArchitectureModels(ctx, templateID, excludeProviders...)
	if err == nil {
		return apiModels, nil
	}

	// Only retry as service when the server returned 404.
	var httpErr *client.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		return nil, err
	}

	apiModels, err = appClient.GetServiceModels(ctx, templateID, excludeProviders...)
	if err != nil {
		// Both lookups failed — the ID is not in the catalog.
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("template '%s' not found as a service or architecture", templateID)
		}

		return nil, err
	}

	return apiModels, nil
}

// getCatalogModelsLocal uses the embedded CatalogProvider directly (no API call).
// Architecture is tried first, then service — matching the image command behaviour.
func getCatalogModelsLocal(ctx context.Context, templateID string, excludeProviders ...string) ([]string, error) {
	provider, err := catalog.NewCatalogProvider(nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create catalog provider: %w", err)
	}

	modelList, err := provider.GetArchitectureModels(ctx, templateID, excludeProviders...)
	if err == nil {
		return modelList, nil
	}

	if !errors.Is(err, catalog.ErrCatalogItemNotFound) {
		return nil, err
	}

	modelList, err = provider.GetServiceModels(ctx, templateID, excludeProviders...)
	if err != nil {
		if errors.Is(err, catalog.ErrCatalogItemNotFound) {
			return nil, fmt.Errorf("template '%s' not found as a service or architecture", templateID)
		}

		return nil, err
	}

	return modelList, nil
}
