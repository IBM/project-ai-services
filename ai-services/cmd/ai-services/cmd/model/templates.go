package model

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	cmdcommon "github.com/project-ai-services/ai-services/cmd/ai-services/cmd/common"
	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	catalogConstants "github.com/project-ai-services/ai-services/internal/pkg/catalog/constants"
	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

type templatesOptions struct {
	componentType string
	provider      string
	output        string
	runtime       string
	showProfiles  bool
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

Each provider is followed by its deployment type: '(local)' or '(remote)'. The local providers that
cannot deploy the model on the runtime are left out.
With --show-profiles, the hardware profiles each local provider supports on the runtime are listed too,
the default one marked.`,
		Example: `  # List all models of the catalog
  ai-services model templates --runtime podman

  # List only LLM models
  ai-services model templates --runtime podman --type llm

  # List the models a provider can serve, with wide output
  ai-services model templates --runtime podman --provider vllm-spyre -o wide

  # List the models with the profiles each local provider supports
  ai-services model templates --runtime podman --show-profiles`,
		Args: cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			if opts.runtime == "" {
				return fmt.Errorf("required flag(s) \"runtime\" not set")
			}

			return cmdcommon.InitAndValidateRuntime(opts.runtime)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true

			return runTemplates(cmd.Context(), opts)
		},
	}

	cmdcommon.ConfigureRuntimeFlag(cmd, &opts.runtime)
	cmd.Flags().StringVarP(&opts.componentType, "type", "t", "", "Filter by model role: llm, embedding, reranker")
	cmd.Flags().StringVarP(&opts.provider, "provider", "p", "", "Filter by provider: vllm-spyre, vllm-cpu, watsonx, hosted_vllm")
	cmd.Flags().StringVarP(&opts.output, "output", "o", "", "Output format (e.g., wide)")
	cmd.Flags().BoolVar(&opts.showProfiles, "show-profiles", false, "Show the profiles each local provider supports on the runtime")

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
	sortCatalogEntries(entries)

	models := deployableModels(ctx, source, entries, opts.runtime)
	if len(models) == 0 {
		logger.Warningln("No Model found")

		return nil
	}

	logger.Infoln("Available Models:")

	for _, m := range models {
		for _, line := range modelLines(m.entry, opts.wide()) {
			logger.Infoln(line)
		}

		// The deploy options always narrow the providers; --show-profiles only controls printing the profiles.
		if opts.showProfiles {
			for _, line := range profileLines(m.entry.Providers, m.deployOptions) {
				logger.Infoln(line)
			}
		}
	}

	return nil
}

// deployableModel is a model that can be deployed on the runtime, with the deploy options that tell how.
type deployableModel struct {
	entry         catalogTypes.ModelCatalogEntry
	deployOptions *catalogTypes.ModelDeployOptions
}

// deployableModels keeps the models with at least one provider that can deploy them on the runtime,
// narrowed to those providers.
func deployableModels(ctx context.Context, source catalogClient.CatalogSource, entries []catalogTypes.ModelCatalogEntry, runtime string) []deployableModel {
	models := make([]deployableModel, 0, len(entries))

	for _, e := range entries {
		deployOptions := localDeployOptions(ctx, source, e, runtime)

		if e = narrowToRuntime(e, deployOptions); len(e.Providers) > 0 {
			models = append(models, deployableModel{entry: e, deployOptions: deployOptions})
		}
	}

	return models
}

// narrowToRuntime drops the local providers that cannot deploy the model on the runtime, i.e. those
// missing from deployOptions. Remote providers are kept. Without deployOptions the entry is unchanged.
func narrowToRuntime(e catalogTypes.ModelCatalogEntry, deployOptions *catalogTypes.ModelDeployOptions) catalogTypes.ModelCatalogEntry {
	if deployOptions == nil {
		return e
	}

	e.Providers = slices.DeleteFunc(slices.Clone(e.Providers), func(p catalogTypes.ModelCatalogProvider) bool {
		return p.DeploymentType == catalogConstants.DeploymentTypeLocal &&
			!slices.ContainsFunc(deployOptions.Providers, func(d catalogTypes.ModelDeployProvider) bool { return d.ID == p.ID })
	})

	return e
}

// localDeployOptions returns the deploy options of the model, which tell which local providers can deploy
// it on the runtime and with which profiles. It returns nil when the model has no local provider or the
// options cannot be read, so the model is still listed, unnarrowed and without profiles.
func localDeployOptions(ctx context.Context, source catalogClient.CatalogSource, e catalogTypes.ModelCatalogEntry, runtime string) *catalogTypes.ModelDeployOptions {
	hasLocal := slices.ContainsFunc(e.Providers, func(p catalogTypes.ModelCatalogProvider) bool {
		return p.DeploymentType == catalogConstants.DeploymentTypeLocal
	})
	if !hasLocal {
		return nil
	}

	deployOptions, err := source.GetModelDeployOptions(ctx, e.ID, runtime)
	if err != nil {
		logger.Warningf("failed to get the deploy options of model '%s': %v", e.ID, err)

		return nil
	}

	return deployOptions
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

	return append(lines, "  Providers (Deployment-Type): "+providersString(e.Providers))
}

// profileLines lists under a "Supported Profiles:" heading, one line per provider of the model that has
// them, the supported profiles with the default one marked. It returns nothing when no provider has
// profiles (e.g. remote ones) or when deployOptions is nil.
func profileLines(providers []catalogTypes.ModelCatalogProvider, deployOptions *catalogTypes.ModelDeployOptions) []string {
	if deployOptions == nil {
		return nil
	}

	var lines []string

	for _, p := range providers {
		i := slices.IndexFunc(deployOptions.Providers, func(d catalogTypes.ModelDeployProvider) bool { return d.ID == p.ID })
		if i < 0 || len(deployOptions.Providers[i].Profiles) == 0 {
			continue
		}

		names := make([]string, 0, len(deployOptions.Providers[i].Profiles))

		for _, profile := range deployOptions.Providers[i].Profiles {
			name := profile.ID
			if profile.Default {
				name += " (default)"
			}

			names = append(names, name)
		}

		lines = append(lines, fmt.Sprintf("    %s: %s", p.ID, strings.Join(names, ", ")))
	}

	if len(lines) == 0 {
		return nil
	}

	return append([]string{"  Supported Profiles:"}, lines...)
}

// providersString lists the providers of a model, each followed by its deployment type.
func providersString(providers []catalogTypes.ModelCatalogProvider) string {
	if len(providers) == 0 {
		return emptyValue
	}

	names := make([]string, 0, len(providers))

	for _, p := range providers {
		names = append(names, fmt.Sprintf("%s (%s)", p.ID, p.DeploymentType))
	}

	return strings.Join(names, ", ")
}
