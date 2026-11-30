package catalog

import (
	"github.com/spf13/cobra"

	"github.com/project-ai-services/ai-services/cmd/ai-services/cmd/common"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/cli/info"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

// NewInfoCmd creates a new info command for the catalog service.
func NewInfoCmd() *cobra.Command {
	var (
		runtimeType string
	)
	cmd := &cobra.Command{
		Use:   "info",
		Short: "Display catalog service information",
		Long: `Retrieve and display catalog service information:
- Service version
- UI endpoint URL
- Backend API endpoint URL`,
		Example: `  # Display catalog service info for podman
  ai-services catalog info --runtime podman

  # Display catalog service info for openshift
  ai-services catalog info --runtime openshift`,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true

			return common.InitAndValidateRuntimeWithPlatformCheck(runtimeType)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return info.Run(cmd.Context(), vars.RuntimeFactory.GetRuntimeType())
		},
	}

	common.ConfigureRuntimeFlag(cmd, &runtimeType)

	return cmd
}
