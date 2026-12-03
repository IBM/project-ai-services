package model

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	catalogClient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	cliUtils "github.com/project-ai-services/ai-services/internal/pkg/cli/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
)

const emptyValue = "-"

func newInfoCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "info [name]",
		Short: "Display model details",
		Long: `Displays the details of a model, local or remote.

Arguments:
  [name] : Model name (required)`,
		Example: `  # Display model information
  ai-services model info granite-llm`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Once precheck passes, silence usage for any *later* internal errors.
			cmd.SilenceUsage = true

			return runInfo(cmd.Context(), args[0])
		},
	}
}

func runInfo(ctx context.Context, name string) error {
	modelClient, err := catalogClient.NewModelClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create model client: %w", err)
	}

	item, err := cliUtils.GetModelByName(ctx, modelClient, name)
	if err != nil {
		return err
	}

	detail, err := modelClient.GetModel(ctx, item.ID)
	if err != nil {
		return fmt.Errorf("failed to get model: %w", err)
	}

	// Every model is always deployed through a worker.
	if detail.Worker == nil || detail.Worker.RuntimeType == "" {
		return fmt.Errorf("model %q has no worker runtime type", name)
	}

	logger.Infoln(renderModelInfo(detail))

	return nil
}

// renderModelInfo formats the model detail as aligned key/value lines.
func renderModelInfo(d *catalogClient.ModelDetail) string {
	var b strings.Builder

	field := func(key, value string) {
		fmt.Fprintf(&b, "%-20s%s\n", key+":", cmp.Or(value, emptyValue))
	}

	field("Name", d.Name)
	field("ID", d.ID)
	field("Type", d.ComponentType.Name)
	field("Deployment Type", d.DeploymentType)
	field("Provider", d.Provider.Name)
	field("Model", d.Model)
	field("Worker", fmt.Sprintf("%s (%s)", d.Worker.Name, d.Worker.RuntimeType))
	field("Resource profile", profileString(d.Profile))
	field("Status", d.Status)
	field("Message", d.Message)
	field("Connected Services", fmt.Sprintf("%d", d.ConnectedServices))
	field("Created At", utils.FormatTime(d.CreatedAt))
	field("Updated At", utils.FormatTime(d.UpdatedAt))

	if len(d.Params) > 0 {
		b.WriteString("Parameters:\n")
		for _, k := range slices.Sorted(maps.Keys(d.Params)) {
			fmt.Fprintf(&b, "  %s: %v\n", k, d.Params[k])
		}
	}

<<<<<<< HEAD
	endpoints := utils.Filter(d.Endpoints, func(e catalogClient.ModelEndpoint) bool { return e.URL != "" })
=======
	endpoints := utils.Filter(d.Endpoints, func(e models.ModelEndpoint) bool { return e.URL != "" })
>>>>>>> 488ef3da (Adding model download cli)
	if len(endpoints) > 0 {
		b.WriteString("Endpoints:\n")
		for _, e := range endpoints {
			fmt.Fprintf(&b, "  - %s: %s\n", e.Type, e.URL)
		}
	}

	if len(d.Applications) > 0 {
		b.WriteString("Applications:\n")
		for _, a := range d.Applications {
			fmt.Fprintf(&b, "  - %s\n", a.Name)
		}
	}

	return strings.TrimRight(b.String(), "\n")
}

// profileString returns the profile as "name (description)", falling back to the id when the
// catalog no longer lists the profile and omitting the description when it is empty.
func profileString(p *catalogClient.ModelProfile) string {
	if p == nil {
		return ""
	}

	name := cmp.Or(p.Name, p.ID)
	if p.Description == "" {
		return name
	}

	return fmt.Sprintf("%s (%s)", name, p.Description)
}
