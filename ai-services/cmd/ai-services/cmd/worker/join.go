package worker

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"strings"

	"github.com/spf13/cobra"

	appBootstrap "github.com/project-ai-services/ai-services/cmd/ai-services/cmd/bootstrap"
	cmdcommon "github.com/project-ai-services/ai-services/cmd/ai-services/cmd/common"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/catalogns"
	catalogUtils "github.com/project-ai-services/ai-services/internal/pkg/catalog/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/cli/flagvalidator"
	"github.com/project-ai-services/ai-services/internal/pkg/logger"
	"github.com/project-ai-services/ai-services/internal/pkg/proxy"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/mock"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime/types"
	"github.com/project-ai-services/ai-services/internal/pkg/utils"
	"github.com/project-ai-services/ai-services/internal/pkg/vars"
	workercaddy "github.com/project-ai-services/ai-services/internal/pkg/worker/caddy"
	workercommon "github.com/project-ai-services/ai-services/internal/pkg/worker/common"
	workerconstants "github.com/project-ai-services/ai-services/internal/pkg/worker/constants"
	workerdeploy "github.com/project-ai-services/ai-services/internal/pkg/worker/deploy"

	"github.com/project-ai-services/ai-services/internal/pkg/constants"
	"github.com/project-ai-services/ai-services/internal/pkg/worker/join"
	workertypes "github.com/project-ai-services/ai-services/internal/pkg/worker/types"
)

const (
	defaultJoinHTTPSPort          = 443
	defaultJoinPrivateIngressPort = 9443
	hostAliasSplitParts           = 2
)

// Flag variables for the worker join command.
var (
	// common flags.
	token              string
	gatewayFingerprint string
	runtimeType        string
	skipChecks         []string

	// podman flags.
	baseDir            string
	httpsPort          int
	privateIngressPort int
	domainName         string
	sslCertPath        string
	sslKeyPath         string
	addHosts           []string
)

var cmd = &cobra.Command{
	Use:   "join <gateway>",
	Short: "Join this node to the catalog as a worker",
	Long: `Deploys the Caddy reverse-proxy on this node, registers with the catalog
gRPC worker-gateway using the bootstrap token, and holds the connection open.

<gateway> is the host:port of the catalog gRPC worker-gateway.

The command runs until interrupted (Ctrl-C). Heartbeats are sent every
30 seconds so the control plane knows this worker is alive.

Obtain a token and the gateway fingerprint first by running on the catalog node:

  ai-services catalog worker register <name>

The fingerprint is the SHA-256 fingerprint of the catalog gateway's server
certificate. The worker uses it to authenticate the gateway before sending the
token, so transfer both values over a trusted channel.`,
	Example: `  # Minimal — required argument + flags only
  ai-services worker join catalog.example.com:9191 \
      --token               <bootstrap-token> \
      --gateway-fingerprint <gateway-fingerprint>

  # Custom base directory and HTTPS port
  ai-services worker join catalog.example.com:9191 \
      --token               <bootstrap-token> \
      --gateway-fingerprint <gateway-fingerprint> \
      --basedir             /data/ai-services \
      --https-port          8443

  # Custom SSL certificate
  ai-services worker join catalog.example.com:9191 \
      --token               <bootstrap-token> \
      --gateway-fingerprint <gateway-fingerprint> \
      --ssl-cert            /path/to/cert.pem \
      --ssl-key             /path/to/key.pem

  # Skip specific bootstrap validation checks
  ai-services worker join catalog.example.com:9191 \
      --token               <bootstrap-token> \
      --gateway-fingerprint <gateway-fingerprint> \
      --skip-validation     rhn,power

  # OpenShift
  ai-services worker join catalog-worker-gateway-ai-services.apps.example.com:443 \
      --runtime             openshift \
      --token               <bootstrap-token> \
      --gateway-fingerprint <gateway-fingerprint>`,
	Args:    cobra.ExactArgs(1),
	PreRunE: joinPreRunE,
	RunE:    joinRunE,
}

func joinPreRunE(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	if err := cmdcommon.InitAndValidateRuntimeWithPlatformCheck(runtimeType); err != nil {
		return err
	}

	if err := cmdcommon.ValidateSkipChecksFlag(cmd); err != nil {
		return err
	}

	// Reject runtime-scoped flags early.
	if err := buildWorkerFlagValidator().Validate(cmd); err != nil {
		return err
	}

	return validateWorkerJoinFlags(cmd.Context())
}

// buildWorkerFlagValidator registers every worker join flag with its runtime scope.
func buildWorkerFlagValidator() *flagvalidator.FlagValidator {
	return cmdcommon.BuildFlagValidator(
		[]string{constants.TokenFlag, constants.GatewayFingerprintFlag},
		[]string{constants.BaseDirFlag, constants.HTTPSPortFlag, constants.PrivateIngressPortFlag, constants.DomainNameFlag, constants.SSLCertFlag, constants.SSLKeyFlag},
		nil,
	)
}

// normalizeGatewayFingerprint rejects a malformed fingerprint before anything is deployed, rather than
// letting the worker pod crash-loop on it, and returns it as lowercase hex so that only validated
// hex reaches the pod's command line.
func normalizeGatewayFingerprint(fingerprint string) (string, error) {
	fp, err := join.ParseGatewayFingerprint(fingerprint)
	if err != nil {
		return "", fmt.Errorf("invalid --%s: %w", constants.GatewayFingerprintFlag, err)
	}

	return hex.EncodeToString(fp), nil
}

func validateWorkerJoinFlags(ctx context.Context) error {
	if token == "" {
		return fmt.Errorf("required flag(s) %q not set", constants.TokenFlag)
	}

	if gatewayFingerprint == "" {
		return fmt.Errorf("required flag(s) %q not set", constants.GatewayFingerprintFlag)
	}

	normalized, err := normalizeGatewayFingerprint(gatewayFingerprint)
	if err != nil {
		return err
	}

	gatewayFingerprint = normalized

	if err := cmdcommon.ValidatePort(httpsPort, "HTTPS port"); err != nil {
		return err
	}

	if err := cmdcommon.ValidatePort(privateIngressPort, "private ingress port"); err != nil {
		return err
	}

	if err := utils.ValidateSSLFlags(sslCertPath, sslKeyPath, domainName); err != nil {
		return err
	}

	for _, h := range addHosts {
		if err := validateAddHost(h); err != nil {
			return err
		}
	}

	return checkNotLocalWorker(ctx)
}

// checkNotLocalWorker returns an error when this node is co-located with the
// catalog control plane, which means it cannot be managed as a standalone worker.
func checkNotLocalWorker(ctx context.Context) error {
	rtType := vars.RuntimeFactory.GetRuntimeType()
	rt, err := runtime.CreateRuntime(rtType, catalogns.Get())
	if err != nil {
		return fmt.Errorf("worker join: init runtime: %w", err)
	}

	var localWorker bool

	switch rtType {
	case types.RuntimeTypeOpenShift:
		localWorker, err = workercommon.IsOpenShiftLocalWorker(ctx, rt)
	default:
		localWorker, err = workercommon.IsPodmanLocalWorker(ctx, rt)
	}

	if err != nil {
		return fmt.Errorf("could not determine LOCAL_WORKER from catalog pod: %w", err)
	}
	if localWorker {
		return fmt.Errorf("the worker is already co-located with the control plane and cannot be joined independently")
	}

	return nil
}

// validateAddHost checks that an --add-host value has the form DOMAIN:IP.
func validateAddHost(h string) error {
	parts := strings.SplitN(h, ":", hostAliasSplitParts)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("invalid --add-host value %q: expected DOMAIN:IP", h)
	}

	if net.ParseIP(parts[1]) == nil {
		return fmt.Errorf("invalid --add-host value %q: %q is not a valid IP address", h, parts[1])
	}

	return nil
}

// parseAddHosts converts the raw --add-host strings into HostAlias structs,
// merging multiple hostnames that share the same IP into a single entry.
func parseAddHosts(raw []string) []workertypes.HostAlias {
	byIP := make(map[string][]string, len(raw))
	order := make([]string, 0, len(raw))

	for _, h := range raw {
		parts := strings.SplitN(h, ":", hostAliasSplitParts)
		domain, ip := parts[0], parts[1]

		if _, seen := byIP[ip]; !seen {
			order = append(order, ip)
		}

		byIP[ip] = append(byIP[ip], domain)
	}

	aliases := make([]workertypes.HostAlias, 0, len(order))
	for _, ip := range order {
		aliases = append(aliases, workertypes.HostAlias{IP: ip, Hostnames: byIP[ip]})
	}

	return aliases
}

// joinRunE provisions the worker node for the given runtime type and returns once
// the deployment is complete.
//
// After DeployWorker returns successfully, 'grpcstream' cmd should be called to open
// the long-lived CommandStream to the catalog control plane.
func joinRunE(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	sslCertPath := catalogUtils.SanitizeFilePath(sslCertPath)
	sslKeyPath := catalogUtils.SanitizeFilePath(sslKeyPath)

	gatewayAddr := args[0]
	if err := cmdcommon.DoBootstrapValidate(ctx, skipChecks); err != nil {
		return err
	}

	return workerdeploy.DeployWorker(ctx, workertypes.DeployOpts{
		WorkerConnectionOptions: workertypes.WorkerConnectionOptions{
			Token:              token,
			GatewayAddr:        gatewayAddr,
			GatewayFingerprint: gatewayFingerprint,
		},
		Options: workertypes.Options{
			CommonWorkerOptions: workertypes.CommonWorkerOptions{
				HostAliases: parseAddHosts(addHosts),
			},
			BaseDir:            baseDir,
			HTTPSPort:          httpsPort,
			PrivateIngressPort: privateIngressPort,
			DomainName:         domainName,
			SSLCertPath:        sslCertPath,
			SSLKeyPath:         sslKeyPath,
		},
		RuntimeType: runtimeType,
	})
}

// configureFlags registers the flags shared by the join and grpcstream
// commands: --token, --gateway-fingerprint, --runtime, --basedir, --https-port,
// --private-ingress-port,
// --ssl-cert, and --ssl-key.
// requireToken controls whether --token and --gateway-fingerprint are marked as required flags.
func configureFlags(c *cobra.Command, requireToken bool) {
	c.Flags().StringVar(&token, constants.TokenFlag, "",
		"Single-use bootstrap token issued by 'catalog worker register' (required).\n"+
			"Example: --token <uuid>\n")
	c.Flags().StringVar(&gatewayFingerprint, constants.GatewayFingerprintFlag, "",
		"SHA-256 fingerprint of the catalog gateway's server certificate, issued by\n"+
			"'catalog worker register' (required). Authenticates the gateway before the\n"+
			"token is sent.\n"+
			"Example: --gateway-fingerprint <64 hex characters>\n")
	if requireToken {
		_ = c.MarkFlagRequired(constants.TokenFlag)
		_ = c.MarkFlagRequired(constants.GatewayFingerprintFlag)
	}

	cmdcommon.ConfigureRuntimeFlag(c, &runtimeType)

	skipCheckDesc := appBootstrap.BuildSkipFlagDescription()
	c.Flags().StringSliceVar(&skipChecks, "skip-validation", []string{}, skipCheckDesc)
	initJoinPodmanFlags(c)
}

func initJoinPodmanFlags(c *cobra.Command) {
	cmdcommon.ConfigurePodmanDeployFlags(c, &baseDir, &httpsPort, defaultJoinHTTPSPort, &privateIngressPort, defaultJoinPrivateIngressPort, &sslCertPath, &sslKeyPath, &domainName)

	c.Flags().StringArrayVar(&addHosts, constants.AddHostFlag, nil,
		"Add an extra entry to the worker pod's /etc/hosts (repeatable).\n"+
			"Format: DOMAIN:IP\n"+
			"Note: Supported for podman runtime only.\n"+
			"Example: --add-host catalog-worker-gateway.example.com:10.20.188.75\n")
}

func newJoinCmd() *cobra.Command {
	configureFlags(cmd, true)

	return cmd
}

var grpcStreamCmd = &cobra.Command{
	Use:    "grpcstream <gateway>",
	Short:  "Connect to the catalog gRPC worker-gateway",
	Hidden: true,
	Args:   cobra.ExactArgs(1),
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		cmd.SilenceUsage = true

		return cmdcommon.InitAndValidateRuntimeWithPlatformCheck(runtimeType)
	},
	RunE: grpcStreamRunE,
}

// grpcStreamRunE starts the long-lived gRPC CommandStream for the worker.
// It is called inside the worker pod after the deploy step (Run) has completed.
//
// For Podman workers it initialises the Podman runtime and builds the local
// Caddy proxy router before opening the stream.
//
// For OpenShift workers it initialises the runtime scoped to the worker
// namespace and opens the stream, since routing is handled natively by the platform.
func grpcStreamRunE(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	gatewayAddr := args[0]

	rt, pr, err := initStreamRuntime(ctx)
	if err != nil {
		return err
	}

	opts := workertypes.GrpcStreamOptions{
		WorkerConnectionOptions: workertypes.WorkerConnectionOptions{
			GatewayAddr:        gatewayAddr,
			Token:              token,
			GatewayFingerprint: gatewayFingerprint,
		},
	}

	if err := join.StartGrpcStream(ctx, rt, pr, opts); err != nil {
		logger.ErrorfCtx(ctx, "%s: %v\n", workerconstants.WorkerJoinErr, err)

		return fmt.Errorf("%s: %w", workerconstants.WorkerJoinErr, err)
	}

	return nil
}

// initStreamRuntime creates the worker's runtime and, when the worker runs a Caddy, the router that
// manages its routes. The router is nil for a worker without Caddy.
func initStreamRuntime(ctx context.Context) (runtime.Runtime, *workercaddy.ProxyRouter, error) {
	switch types.RuntimeType(runtimeType) {
	case types.RuntimeTypePodman:
		rt, err := runtime.CreateRuntime(types.RuntimeTypePodman, "")
		if err != nil {
			return nil, nil, fmt.Errorf("worker grpcstream: init runtime: %w", err)
		}

		// Must happen after Setup so the Caddy pod is running and its admin port is discoverable.
		if mock.Enabled() {
			return rt, workercaddy.NewInMemoryProxyRouter(), nil
		}

		pr, err := workercaddy.NewProxyRouter(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("worker grpcstream: init local Caddy manager: %w", err)
		}

		return rt, pr, nil
	case types.RuntimeTypeOpenShift:
		rt, err := runtime.CreateRuntime(types.RuntimeTypeOpenShift, catalogns.Get())
		if err != nil {
			return nil, nil, fmt.Errorf("worker grpcstream: init runtime: %w", err)
		}

		// The worker chart deploys a Caddy pod (CADDY_ADMIN_URL) for remote workers only; the
		// co-located local worker shares the control plane's network and has none.
		if utils.GetEnv(proxy.CaddyAdminURLEnvVar, "") == "" {
			return rt, nil, nil
		}

		pr, err := workercaddy.NewProxyRouter(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("worker grpcstream: init local Caddy manager: %w", err)
		}

		return rt, pr, nil
	default:
		return nil, nil, fmt.Errorf("unsupported runtime type: %s", runtimeType)
	}
}

func newGrpcStreamCmd() *cobra.Command {
	configureFlags(grpcStreamCmd, false)

	return grpcStreamCmd
}
