package model

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

type templatesOptions struct {
	componentType string
	provider      string
	output        string
}

func (o templatesOptions) wide() bool {
	return strings.ToLower(o.output) == "wide"
}

func newTemplatesCmd() *cobra.Command {
	var opts templatesOptions

	cmd := &cobra.Command{
		Use:   "templates",
		Short: "Lists the models of the catalog that can be deployed",
		Long: `Lists the models of the catalog (local and remote) with the providers that can serve them.
Use them with the --model and --params flags of "application create".

Providers are marked '(default)' when they deploy the model if none is chosen and '(remote)' when they are remote.`,
		Example: `  # List all models of the catalog
  ai-services model templates

  # List only LLM models
  ai-services model templates --type llm

  # List the models a provider can serve, with wide output
  ai-services model templates --provider vllm-spyre -o wide`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true

			return runTemplates(cmd.Context(), opts)
		},
	}

	cmd.Flags().StringVarP(&opts.componentType, "type", "t", "", "Filter by model role: llm, embedding, reranker")
	cmd.Flags().StringVarP(&opts.provider, "provider", "p", "", "Filter by provider: vllm-spyre, vllm-cpu, watsonx, hosted_vllm")
	cmd.Flags().StringVarP(&opts.output, "output", "o", "", "Output format (e.g., wide)")

	return cmd
}

func runTemplates(ctx context.Context, opts templatesOptions) error {
	// NewCatalogSource tries the API first, falls back to the embedded
	// catalog when the user is not logged in.
	source, err := catalogClient.NewCatalogSource(ctx)
	if err != nil {
		return err
	}

	entries, err := source.ListCatalogModels(ctx, opts.componentType)
	if err != nil {
		return fmt.Errorf("failed to list catalog models: %w", err)
	}

	entries = filterByProvider(entries, opts.provider)
	if len(entries) == 0 {
		logger.Warningln("No Model found")

		return nil
	}

	sortCatalogEntries(entries)

	logger.Infoln("Available Models:")

	for _, e := range entries {
		for _, line := range modelLines(e, opts.wide()) {
			logger.Infoln(line)
		}
	}

	return nil
}

// filterByProvider keeps only the entries served by the provider and narrows their providers to it.
// An empty provider keeps everything.
func filterByProvider(entries []catalogTypes.ModelCatalogEntry, provider string) []catalogTypes.ModelCatalogEntry {
	if provider == "" {
		return entries
	}

	filtered := make([]catalogTypes.ModelCatalogEntry, 0, len(entries))

	for _, e := range entries {
		e.Providers = slices.DeleteFunc(slices.Clone(e.Providers), func(p catalogTypes.ModelCatalogProvider) bool {
			return !strings.EqualFold(p.ID, provider)
		})
		if len(e.Providers) == 0 {
			continue
		}

		filtered = append(filtered, e)
	}

	return filtered
}

// sortCatalogEntries sorts the entries by component type, then by model ID.
func sortCatalogEntries(entries []catalogTypes.ModelCatalogEntry) {
	slices.SortFunc(entries, func(a, b catalogTypes.ModelCatalogEntry) int {
		return cmp.Or(cmp.Compare(a.ComponentType.ID, b.ComponentType.ID), cmp.Compare(a.ID, b.ID))
	})
}

// modelLines formats a model as a list item: its ID and name, then its details. The certifying
// party is only shown with wide output.
func modelLines(e catalogTypes.ModelCatalogEntry, outputWide bool) []string {
	title := e.ID
	if e.Name != "" {
		title = fmt.Sprintf("%s (%s)", e.ID, e.Name)
	}

	lines := []string{"- " + title}

	if e.Description != "" {
		lines = append(lines, "  Description: "+e.Description)
	}

	lines = append(lines, "  Type: "+cmp.Or(e.ComponentType.ID, emptyValue))

	if outputWide {
		lines = append(lines, "  Certified By: "+cmp.Or(e.CertifiedBy, emptyValue))
	}

	return append(lines, "  Providers: "+providersString(e.Providers))
}

// providersString lists the providers of a model, marking the default and the remote ones.
func providersString(providers []catalogTypes.ModelCatalogProvider) string {
	if len(providers) == 0 {
		return emptyValue
	}

	names := make([]string, 0, len(providers))

	for _, p := range providers {
		name := p.ID

		if p.DefaultModel {
			name += " (default)"
		}

		if p.DeploymentType == catalogConstants.DeploymentTypeRemote {
			name += " (remote)"
		}

		names = append(names, name)
	}

	return strings.Join(names, ", ")
}
