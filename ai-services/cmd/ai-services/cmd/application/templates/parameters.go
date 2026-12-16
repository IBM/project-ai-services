package templates

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	cmdcommon "github.com/project-ai-services/ai-services/cmd/ai-services/cmd/common"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

// currentRuntime returns the current runtime type as a string.
func currentRuntime() string {
	return string(vars.RuntimeFactory.GetRuntimeType())
}

var (
	templateID  string
	runtimeType string
)

// NewParametersCmd creates the parameters subcommand.
func NewParametersCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "parameters",
		Short: "Display supported parameters for a specific template",
		Long:  `Display all supported parameters for a specific template ID (service or architecture) from the catalog`,
		Example: `  # Display parameters for a service
  ai-services application templates parameters --template digitize --runtime podman

  # Display parameters for an architecture
  ai-services application templates parameters --template rag --runtime podman`,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return cmdcommon.InitAndValidateRuntime(runtimeType)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true

			if templateID == "" {
				return fmt.Errorf("--template flag is required")
			}

			// NewCatalogSource tries the API first, falls back to the embedded
			// catalog when the user is not logged in.
			source, err := catalogClient.NewCatalogSource(cmd.Context())
			if err != nil {
				return err
			}

			// Try to display as architecture first
			if err := displayArchitectureParameters(cmd.Context(), source, templateID); err == nil {
				return nil
			}

			// Try to display as service
			if err := displayServiceParameters(cmd.Context(), source, templateID); err == nil {
				return nil
			}

			return fmt.Errorf("template '%s' not found as service or architecture", templateID)
		},
	}

	cmdcommon.ConfigureRuntimeFlag(cmd, &runtimeType)
	cmd.Flags().StringVar(&templateID, "template", "", "Template ID (service or architecture)")
	_ = cmd.MarkFlagRequired("template")

	return cmd
}

// displayServiceParameters loads a service and displays its parameters.
func displayServiceParameters(ctx context.Context, source catalogClient.CatalogSource, serviceID string) error {
	deployOpts, err := source.GetServiceDeployOptions(ctx, serviceID, currentRuntime())
	if err != nil {
		return fmt.Errorf("failed to get deploy options for service '%s': %w", serviceID, err)
	}

	logger.Infof("Supported Parameters for '%s':", serviceID)

	count := displayDeployOptionsParameters(ctx, source, deployOpts, nil)
	if count == 0 {
		logger.Infoln("  No configurable parameters")
	}

	return nil
}

// displayArchitectureParameters loads an architecture and displays parameters for all its services.
func displayArchitectureParameters(ctx context.Context, source catalogClient.CatalogSource, archID string) error {
	arch, err := source.LoadArchitecture(ctx, archID)
	if err != nil {
		return err
	}

	logger.Infof("Supported Parameters for '%s':", archID)

	// Track displayed components to avoid duplicates across services
	displayedComponents := make(map[string]bool)

	count := 0
	// Display parameters for each service in the architecture.
	// Log a warning if a service fails so the user knows output may be incomplete.
	for _, svcRef := range arch.Services {
		deployOpts, err := source.GetServiceDeployOptions(ctx, svcRef.ID, currentRuntime())
		if err != nil {
			logger.Warningf("skipping parameters for service '%s': %v", svcRef.ID, err)

			continue
		}
		count += displayDeployOptionsParameters(ctx, source, deployOpts, displayedComponents)
	}

	if count == 0 {
		logger.Infoln("  No configurable parameters")
	}

	return nil
}

// displayDeployOptionsParameters displays service and component parameters from deploy options.
// If displayedComponents map is provided, it tracks and skips duplicate component providers.
func displayDeployOptionsParameters(ctx context.Context, source catalogClient.CatalogSource, deployOpts *catalogTypes.DeployOptionsService, displayedComponents map[string]bool) int {
	count := 0

	// Display the service's own parameters
	schema, err := source.GetServiceParams(ctx, deployOpts.ID, currentRuntime())
	if err == nil && schema != nil {
		count += displaySchemaParameters(schema, deployOpts.ID)
	}

	// Display parameters for each component provider
	for _, comp := range deployOpts.Components {
		for _, provider := range comp.Providers {
			componentKey := fmt.Sprintf("%s.%s", comp.Type, provider.ID)

			// Skip if already displayed (only when tracking duplicates)
			if displayedComponents != nil {
				if displayedComponents[componentKey] {
					continue
				}
				displayedComponents[componentKey] = true
			}

			schema, err := source.GetComponentProviderParams(ctx, comp.Type, provider.ID, currentRuntime())
			if err == nil && schema != nil {
				count += displaySchemaParameters(schema, componentKey)
			}
		}
	}

	return count
}

// displaySchemaParameters displays parameters from a schema with the given prefix.
func displaySchemaParameters(schema map[string]any, prefix string) int {
	properties, ok := schema["properties"].(map[string]any)
	if !ok || len(properties) == 0 {
		return 0
	}

	return displayPropertiesRecursive(properties, prefix)
}

// displayPropertiesRecursive recursively displays properties, handling nested objects.
// It skips fields marked with "x-ui-only": true (UI-only fields with no CLI meaning).
func displayPropertiesRecursive(properties map[string]any, prefix string) int {
	count := 0

	for paramName, propValue := range properties {
		prop, ok := propValue.(map[string]any)
		if !ok {
			continue
		}

		// Skip fields explicitly marked as UI-only
		if uiOnly, _ := prop["x-ui-only"].(bool); uiOnly {
			continue
		}

		propType, _ := prop["type"].(string)
		description := cleanDescription(prop["description"])

		// If this is an object type with nested properties, recurse into it
		if propType == "object" {
			if nestedProps, ok := prop["properties"].(map[string]any); ok {
				count += displayPropertiesRecursive(nestedProps, fmt.Sprintf("%s.%s", prefix, paramName))

				continue
			}
		}

		// Append default value if present and not empty
		if defaultValue, hasDefault := prop["default"]; hasDefault && defaultValue != nil && defaultValue != "" {
			logger.Infof("  %s.%s: %s (Default: %v)", prefix, paramName, description, defaultValue)
		} else {
			logger.Infof("  %s.%s: %s", prefix, paramName, description)
		}
		count++
	}

	return count
}

// cleanDescription normalises a JSON schema description for CLI display:
// it collapses newlines to spaces and strips markdown bold markers.
func cleanDescription(raw any) string {
	s, _ := raw.(string)
	if s == "" {
		return ""
	}

	// Collapse newlines (and surrounding whitespace) to a single space
	s = strings.Join(strings.Fields(s), " ")

	// Strip markdown bold: **text** → text
	s = strings.ReplaceAll(s, "**", "")

	return s
}
