package types

// WorkerConnectionOptions carries the gateway address and bootstrap token
// shared by all worker join variants.
type WorkerConnectionOptions struct {
	// GatewayAddr is the host:port of the catalog gRPC worker-gateway,
	// e.g. "catalog.example.com:9191".
	GatewayAddr string

	// Token is the single-use bootstrap token issued by
	// `ai-services catalog worker register`.
	Token string

	// GatewayFingerprint is the SHA-256 fingerprint of the catalog gateway's
	// server certificate, issued alongside Token by
	// `ai-services catalog worker register`. It authenticates the gateway
	// during first enrollment, before the token is sent. Not needed once the
	// worker holds valid mTLS credentials.
	GatewayFingerprint string
}

// PodmanWorkerOptions carries everything needed to join a worker to the catalog control plane.
type PodmanWorkerOptions struct {
	WorkerConnectionOptions

	// Setup holds the options for setting up this worker node (Caddy proxy,
	// model storage, etc.). Setup runs before the gRPC handshake so the
	// worker is ready to serve routes as soon as it connects.
	Setup Options
}

// HostAlias maps an IP address to one or more hostnames, injected into the
// worker pod's /etc/hosts file via the Kubernetes hostAliases spec field.
type HostAlias struct {
	IP        string
	Hostnames []string
}

// CommonWorkerOptions holds options that are shared across all runtime types.
type CommonWorkerOptions struct {
	// HostAliases is an optional list of extra /etc/hosts entries to inject
	// into the worker pod. Each entry is supplied via --add-host=DOMAIN:IP on
	// the CLI and is rendered into the pod spec's hostAliases field.
	HostAliases []HostAlias
}

// OpenshiftWorkerOptions carries everything needed to join a worker to the catalog control plane.
type OpenshiftWorkerOptions struct {
	WorkerConnectionOptions
	CommonWorkerOptions

	// CaddyEnabled deploys the worker's Caddy pod, Service and Route. It is false for the
	// co-located local worker, which shares the control plane's network and uses its Caddy.
	CaddyEnabled bool
}

// GrpcStreamOptions carries everything needed to join a worker to the catalog control plane.
type GrpcStreamOptions struct {
	WorkerConnectionOptions
}

// Options carries the parameters needed to set up the worker node.
type Options struct {
	CommonWorkerOptions

	// BaseDir is the host directory used for worker data / config volumes
	// (Caddy config, models, etc.).
	// Set once at first join; ignored on subsequent runs if already deployed.
	BaseDir string
	// HTTPSPort is the host port Caddy binds for HTTPS traffic, e.g. "443".
	// Set once at first join; ignored on subsequent runs if already deployed.
	HTTPSPort int
	// PrivateIngressPort is the host port Caddy binds for private ingress traffic, e.g. "9443".
	// Set once at first join; ignored on subsequent runs if already deployed.
	PrivateIngressPort int

	// DomainName is an optional custom domain suffix for self-signed certificates.
	// If empty, Caddy uses wildcard DNS format: <service>.<ip>.nip.io.
	DomainName string
	// SSLCertPath is the path to a user-provided SSL certificate (PEM).
	// Must be used together with SSLKeyPath.
	SSLCertPath string
	// SSLKeyPath is the path to a user-provided SSL private key (PEM).
	// Must be used together with SSLCertPath.
	SSLKeyPath string
}

type DeployOpts struct {
	WorkerConnectionOptions
	Options
	RuntimeType string
}
