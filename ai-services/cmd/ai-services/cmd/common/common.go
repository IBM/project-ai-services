// Package common provides CLI helpers shared across all top-level commands
// (catalog, worker, bootstrap, etc.).
package common

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/project-ai-services/ai-services/internal/pkg/bootstrap"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/catalogns"
	catalogclient "github.com/project-ai-services/ai-services/internal/pkg/catalog/client"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/flagvalidator"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/helpers"
	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
)

const (
	minPort = 1
	maxPort = 65535

	namespaceFlag = "namespace"
)

// namespaceValue is a pflag.Value that stores the namespace in the catalogns package,
// which validates it.
type namespaceValue struct{}

// ValidatePort validates that a port number is within the valid TCP/UDP range (1-65535).
func ValidatePort(port int, name string) error {
	if port < minPort || port > maxPort {
		return fmt.Errorf("invalid %s %d: must be between %d and %d", name, port, minPort, maxPort)
	}

	return nil
}

// ListAllTemplateIDs returns the unique IDs of every architecture and service in the catalog.
// The catalog server is used when a session is available, so custom bundle templates are
// included; otherwise the embedded catalog is used.
func ListAllTemplateIDs(ctx context.Context) ([]string, error) {
	source, err := catalogclient.NewCatalogSource(ctx)
	if err != nil {
		return nil, err
	}

	architectures, err := source.ListArchitectures(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list architectures: %w", err)
	}

	services, err := source.ListServices(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list services: %w", err)
	}

	seen := make(map[string]bool, len(architectures)+len(services))
	ids := make([]string, 0, len(architectures)+len(services))
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	for _, arch := range architectures {
		add(arch.ID)
	}
	for _, svc := range services {
		add(svc.ID)
	}

	return ids, nil
}

// InitAndValidateRuntime validates the runtime flag value and initialises
// vars.RuntimeFactory without checking platform support. Use it in commands
// that only read catalog/template data and can run on any platform
// (e.g. application model, image, templates).
func InitAndValidateRuntime(runtimeType string) error {
	if runtimeType == "" {
		return fmt.Errorf("required flag(s) \"runtime\" not set")
	}

	rt := types.RuntimeType(runtimeType)
	if !rt.Valid() {
		return fmt.Errorf("invalid runtime type: %s (must be 'podman' or 'openshift'). Please specify runtime using --runtime flag", runtimeType)
	}

	vars.RuntimeFactory = runtime.NewRuntimeFactory(rt)
	logger.Debugf("Using runtime: %s\n", rt)

	return nil
}

// InitAndValidateRuntimeWithPlatformCheck validates the runtime flag value, initialises
// vars.RuntimeFactory, and checks platform support. It must be called in
// PreRunE before any code that reads vars.RuntimeFactory.
func InitAndValidateRuntimeWithPlatformCheck(runtimeType string) error {
	if err := InitAndValidateRuntime(runtimeType); err != nil {
		return err
	}

	return utils.CheckPodmanPlatformSupport(types.RuntimeType(runtimeType))
}

// ConfigureRuntimeFlag registers the --runtime / -r flag on cmd and marks it
// required. Use this in every command that must know the runtime up-front
// (must-gather, catalog configure/apiserver/info/uninstall, worker join/reset/uninstall).
func ConfigureRuntimeFlag(cmd *cobra.Command, runtimeType *string) {
	cmd.Flags().StringVarP(runtimeType, constants.RuntimeFlag, "r", "",
		fmt.Sprintf("runtime to use (options: %s, %s) (required)", types.RuntimeTypePodman, types.RuntimeTypeOpenShift))
	_ = cmd.MarkFlagRequired(constants.RuntimeFlag)
}

// ConfigurePersistentRuntimeFlag registers the persistent --runtime / -r flag on cmd and marks it required.
// Use this on parent commands whose subcommands inherit the runtime flag (e.g., bootstrap).
func ConfigurePersistentRuntimeFlag(cmd *cobra.Command, runtimeType *string) {
	cmd.PersistentFlags().StringVarP(runtimeType, constants.RuntimeFlag, "r", "",
		fmt.Sprintf("runtime to use (options: %s, %s) (required)", types.RuntimeTypePodman, types.RuntimeTypeOpenShift))
	_ = cmd.MarkPersistentFlagRequired(constants.RuntimeFlag)
}

// ConfigureNamespaceFlag registers the hidden, dev-only persistent --namespace flag on cmd.
// It overrides the OpenShift namespace for the catalog and worker, so multiple catalogs
// can coexist on one cluster. Use it only on the catalog and worker parent commands.
func ConfigureNamespaceFlag(cmd *cobra.Command) {
	cmd.PersistentFlags().Var(namespaceValue{}, namespaceFlag, "OpenShift namespace for the catalog and worker")
	_ = cmd.PersistentFlags().MarkHidden(namespaceFlag)
}

func (namespaceValue) String() string { return catalogns.Get() }

func (namespaceValue) Set(s string) error { return catalogns.Set(s) }

func (namespaceValue) Type() string { return "string" }

// ValidateSkipChecksFlag validates the skip-validation flag for the current runtime.
func ValidateSkipChecksFlag(cmd *cobra.Command) error {
	skipChecks, err := cmd.Flags().GetStringSlice("skip-validation")
	if err != nil {
		return err
	}
	if len(skipChecks) == 0 {
		return nil
	}

	validChecks := make(map[string]bool, len(bootstrap.GetRulesForRuntime()))
	for _, r := range bootstrap.GetRulesForRuntime() {
		validChecks[r.Name()] = true
	}

	for _, s := range skipChecks {
		if !validChecks[s] {
			return fmt.Errorf("invalid skip-validation value '%s' for runtime '%s'", s, vars.RuntimeFactory.GetRuntimeType())
		}
	}

	return nil
}

// DoBootstrapValidate runs the bootstrap validation checks for the active runtime, skipping any requested checks.
func DoBootstrapValidate(ctx context.Context, skipChecks []string) error {
	skip := helpers.ParseSkipChecks(skipChecks)
	if len(skip) > 0 {
		logger.Warningf("Skipping validation checks (skipped: %v)\n", skipChecks)
	}

	factory := bootstrap.NewBootstrapFactory(vars.RuntimeFactory.GetRuntimeType())
	if err := factory.Validate(ctx, skip); err != nil {
		return fmt.Errorf("bootstrap validation failed: %w", err)
	}

	return nil
}

func ValidateResetFlag(cmd *cobra.Command, flagName string, skipFlags ...string) error {
	// Check that no configuration parameters are provided with reset flag
	var invalidFlags []string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if f.Name == flagName || f.Name == constants.RuntimeFlag || f.Name == namespaceFlag {
			// Skip reset flag, runtime and namespace (selects the target, not a config parameter)
			return
		}
		for _, skip := range skipFlags {
			if f.Name == skip {
				return
			}
		}
		invalidFlags = append(invalidFlags, "--"+f.Name)
	})
	if len(invalidFlags) > 0 {
		return fmt.Errorf("the following flags cannot be used with --%s: %v", flagName, invalidFlags)
	}

	return nil
}

// ConfigurePodmanDeployFlags registers the --basedir, --https-port, --private-ingress-port, --ssl-cert,
// --ssl-key, and --domain-name flags on cmd. It is shared by commands that deploy
// a podman-backed service (e.g. "worker join" and "catalog configure").
// defaultHTTPSPort is used as the default value for --https-port.
// defaultPrivateIngressPort is used as the default value for --private-ingress-port.
func ConfigurePodmanDeployFlags(cmd *cobra.Command, baseDir *string, httpsPort *int, defaultHTTPSPort int, privateIngressPort *int, defaultPrivateIngressPort int, sslCertPath, sslKeyPath, domainName *string) {
	cmd.Flags().StringVar(baseDir, constants.BaseDirFlag, "",
		"Base directory for AI Launchpad data (models, caddy, etc.) on this worker.\n"+
			"Defaults to "+constants.DefaultBaseDir+" when not specified.\n"+
			"Note: Supported for podman runtime only.\n"+
			"Example: --basedir /var/lib/ai-services\n")

	cmd.Flags().IntVar(httpsPort, constants.HTTPSPortFlag, defaultHTTPSPort,
		"Custom HTTPS port to expose the service endpoints externally.\n"+
			"Note: Supported for podman runtime only.\n"+
			"Example: --https-port 8443\n")

	cmd.Flags().IntVar(privateIngressPort, constants.PrivateIngressPortFlag, defaultPrivateIngressPort,
		"Custom private ingress port for service-to-service communication.\n"+
			"Note: Supported for podman runtime only.\n"+
			"Example: --private-ingress-port 9444\n")

	cmd.Flags().StringVar(domainName, constants.DomainNameFlag, "",
		"Custom domain name for self-signed certificates.\n"+
			"If not provided, uses wildcard DNS format: <service>.<ip>.nip.io\n"+
			"If a custom SSL certificate/key pair is provided, the domain is extracted from the certificate and this flag is ignored.\n"+
			"Note: Supported for podman runtime only.\n"+
			"Example: --domain-name example.com\n")

	ConfigureSSLFlags(cmd, sslCertPath, sslKeyPath)
}

func ConfigureSSLFlags(cmd *cobra.Command, sslCertPath, sslKeyPath *string) {
	cmd.Flags().StringVar(sslCertPath, constants.SSLCertFlag, "",
		"Path to user-provided SSL certificate (optional).\n"+
			"Must be used together with --ssl-key.\n"+
			"Certificate must contain wildcard SAN entry (e.g., *.example.com).\n"+
			"Note: Supported for podman runtime only.\n"+
			"Example: --ssl-cert /path/to/cert.pem\n")

	cmd.Flags().StringVar(sslKeyPath, constants.SSLKeyFlag, "",
		"Path to user-provided SSL private key (optional).\n"+
			"Must be used together with --ssl-cert.\n"+
			"Note: Supported for podman runtime only.\n"+
			"Example: --ssl-key /path/to/key.pem\n")
}

// ConfigurePodmanResetFlags registers the --reset-podman-auth and --reset-certificate
// boolean flags on cmd. It is shared by commands that support both reset operations
// (e.g. "worker reset" and "catalog configure").
func ConfigurePodmanResetFlags(cmd *cobra.Command, resetPodmanAuth, resetCertificate *bool) {
	cmd.Flags().BoolVar(
		resetPodmanAuth,
		constants.ResetPodmanAuthFlag,
		false,
		"Reset podman authentication using the system's current auth.json.\n"+
			"Note: Supported for podman runtime only.\n",
	)

	cmd.Flags().BoolVar(
		resetCertificate,
		constants.ResetSSLCertFlag,
		false,
		"Reset the Caddy SSL certificates by loading new custom certificates.\n"+
			"Requires --ssl-cert and --ssl-key flags to specify the new certificate files.\n"+
			"This will reload the certificates in Caddy without restarting the pod.\n"+
			"Note: Supported for podman runtime only.\n",
	)
}

// ConfigureSkipUpgradeFlag registers the --skip-upgrade flag on cmd.
// Used by commands that apply OpenShift operator configurations (bootstrap, bootstrap configure).
func ConfigureSkipUpgradeFlag(cmd *cobra.Command, skipUpgrade *bool) {
	cmd.Flags().BoolVar(skipUpgrade, constants.SkipUpgradeFlag, false,
		"Skip the upgrade prompt for already-installed OCP operators.\n"+
			"By default, the user is prompted to upgrade them to the versions defined in AI Services.\n"+
			"Note: Supported for openshift runtime only.")
}

func ValidateResetCertificateFlags(cmd *cobra.Command, flagName, sslCertPath, sslKeyPath, domainName string, skipFlags ...string) error {
	// Require SSL certificate flags with reset-certificate
	if sslCertPath == "" || sslKeyPath == "" {
		return fmt.Errorf("--ssl-cert and --ssl-key are required when using --reset-certificate")
	}

	if err := utils.ValidateSSLFlags(sslCertPath, sslKeyPath, domainName); err != nil {
		return err
	}

	// Check that no other configuration parameters are provided with reset-certificate flag
	// Allow ssl-cert and ssl-key since they are required for this operation
	allSkipFlags := append([]string{"ssl-cert", "ssl-key"}, skipFlags...)

	return ValidateResetFlag(cmd, flagName, allSkipFlags...)
}

// BuildFlagValidator is a generic helper that constructs a FlagValidator from
// the provided per-scope flag name slices.
func BuildFlagValidator(commonFlags, podmanFlags, openShiftFlags []string) *flagvalidator.FlagValidator {
	rt := vars.RuntimeFactory.GetRuntimeType()
	builder := flagvalidator.NewFlagValidatorBuilder(rt)

	for _, f := range commonFlags {
		builder.AddCommonFlag(f, nil)
	}
	for _, f := range podmanFlags {
		builder.AddPodmanFlag(f, nil)
	}
	for _, f := range openShiftFlags {
		builder.AddOpenShiftFlag(f, nil)
	}

	return builder.Build()
}
