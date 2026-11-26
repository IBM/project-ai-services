package application

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	appTemplates "github.com/project-ai-services/ai-services/cmd/ai-services/cmd/application/templates"
	cmdcommon "github.com/project-ai-services/ai-services/cmd/ai-services/cmd/common"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

var runtimeType string

var templatesCmd = &cobra.Command{
	Use:   "templates",
	Short: "Lists the offered application templates, their supported parameters and models",
	Long:  `Retrieves information about the offered application templates and their supported parameters`,
	Example: `  For Podman:
  # List all available application templates (Podman)
  ai-services application templates --runtime podman

  # List parameters for a specific template (see subcommand)
  ai-services application templates parameters --template digitize --runtime podman

  # List the models of a specific template (see subcommand)
  ai-services application templates models --template rag --runtime podman

  For OpenShift:
  # List all available application templates (OpenShift)
  ai-services application templates --runtime openshift

  # List parameters for a specific template (see subcommand)
  ai-services application templates parameters --template digitize --runtime openshift

  # List the models of a specific template (see subcommand)
  ai-services application templates models --template rag --runtime openshift`,
	PreRunE: func(cmd *cobra.Command, args []string) error {
		// --runtime is required for templates: listing templates uses the runtime
		// to filter supported parameter sets.
		return cmdcommon.InitAndValidateRuntime(runtimeType)
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		// Once precheck passes, silence usage for any *later* internal errors.
		cmd.SilenceUsage = true

		// Use catalog templates listing (architectures and services)
		return listCatalogTemplates(cmd)
	},
}

func init() {
	cmdcommon.ConfigureRuntimeFlag(templatesCmd, &runtimeType)

	// Add parameters subcommand
	templatesCmd.AddCommand(appTemplates.NewParametersCmd())

	// Add models subcommand
	templatesCmd.AddCommand(appTemplates.NewModelsCmd())
}

// listCatalogTemplates lists architectures, services, and components from the catalog.
// It always tries the API first and falls back to the embedded catalog when the
// API is unreachable or the user is not logged in.
func listCatalogTemplates(cmd *cobra.Command) error {
	source, err := catalogClient.NewCatalogSource(cmd.Context())
	if err != nil {
		return err
	}

	runtimeType := string(vars.RuntimeFactory.GetRuntimeType())

	architectures, err := source.ListArchitectures(cmd.Context())
	if err != nil {
		return fmt.Errorf("failed to list architectures: %w", err)
	}

	services, err := source.ListServices(cmd.Context())
	if err != nil {
		return fmt.Errorf("failed to list services: %w", err)
	}

	// Section 1: Deployment Architectures with list of services
	logger.Infoln("Available Deployment Architectures:")
	for _, arch := range architectures {
		displayArchitectureWithServiceList(arch)
	}

	// Section 2: Deployment Services with metadata and required components
	logger.Infoln("\nAvailable Services:")
	for _, svc := range services {
		displayServiceWithComponents(cmd.Context(), source, svc, runtimeType)
	}

	// Inform user about parameters subcommand
	logger.Infof("\nTo list supported parameters for each template use: ai-services application templates parameters --template <Template ID> --runtime %s\n", runtimeType)
	logger.Infof("To list the models that can be chosen for each template use: ai-services application templates models --template <Template ID> --runtime %s\n", runtimeType)

	return nil
}

// displayArchitectureWithServiceList displays an architecture with just the list of service IDs.
func displayArchitectureWithServiceList(arch catalogTypes.ArchitectureSummary) {
	logger.Infof("- %s (%s)", arch.ID, arch.Name)
	if arch.Description != "" {
		logger.Infof("  Description: %s", arch.Description)
	}

	// Display list of services in this architecture
	if len(arch.Services) > 0 {
		logger.Infoln("  Services:")
		for _, svcID := range arch.Services {
			logger.Infof("     - %s", svcID)
		}
	}
}

// displayServiceWithComponents displays a service with its metadata and required components.
// It calls GetServiceDeployOptions so that custom bundle providers from the catalog volume
// are included alongside the embedded ones.
func displayServiceWithComponents(ctx context.Context, source catalogClient.CatalogSource, svc catalogTypes.ServiceSummary, runtimeType string) {
	logger.Infof("- %s (%s)", svc.ID, svc.Name)
	if svc.Description != "" {
		logger.Infof("  Description: %s", svc.Description)
	}

	if len(svc.Dependencies) == 0 {
		return
	}

	deployOpts, err := source.GetServiceDeployOptions(ctx, svc.ID, runtimeType)
	if err != nil {
		// Fall back to dependency IDs only — better than nothing.
		logger.Infoln("  Required Components:")
		for _, dep := range svc.Dependencies {
			logger.Infof("    %s: (providers unavailable)", dep.ID)
		}

		return
	}

	logger.Infoln("  Required Components:")
	for _, comp := range deployOpts.Components {
		providerIDs := make([]string, 0, len(comp.Providers))
		for _, p := range comp.Providers {
			providerIDs = append(providerIDs, p.ID)
		}

		if len(providerIDs) > 0 {
			logger.Infof("    %s: %s", comp.Type, strings.Join(providerIDs, ", "))
		} else {
			logger.Infof("    %s: (no providers available)", comp.Type)
		}
	}
}
