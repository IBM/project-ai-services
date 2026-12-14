package constants

import "time"

const (
	AIServices           = "ai-services"
	PodStartOn           = "on"
	PodStartOff          = "off"
	OperatorPollInterval = 5 * time.Second
	OperatorPollTimeout  = 3 * time.Minute

	// HelmTimeout is the default timeout for a Helm install/upgrade operation.
	HelmTimeout = 20 * time.Minute
	// HelmUninstallTimeout is the default timeout for a Helm uninstall operation.
	HelmUninstallTimeout = 5 * time.Minute
	// AppDeployTimeout is the maximum time to wait for a application deployment to complete.
	AppDeployTimeout = 20 * time.Minute
	// ModelDownloadTimeout is the maximum time to wait for a model download container to exit.
	ModelDownloadTimeout = 30 * time.Minute
	// ModelDownloadPollInterval is how often a model download container is checked for completion.
	ModelDownloadPollInterval = 10 * time.Second
	// IsvcPollInterval is the interval between KServe InferenceService readiness polls.
	IsvcPollInterval       = 15 * time.Second
	VersionV2              = "v2"
	DSCKind                = "DataScienceCluster"
	DSCIKind               = "DSCInitialization"
	ErrSecretNotFound      = "no secret with name or id"
	CaddyServerName        = "ai_services" // Caddy server name used for route registration
	SpyreOperatorPackage   = "spyre-operator"
	SpyreClusterPolicyName = "spyreclusterpolicy"
	SpyreGroup             = "spyre.ibm.com"
	SpyreVersion           = "v1alpha1"
	SpyreKind              = "SpyreClusterPolicy"
	SMTLevel               = 2
	TemplateNoValue        = "<no value>" // TemplateNoValue is the placeholder string produced by Go text/template when a field is missing.
)

// Service names, used as service token audiences.
const (
	ServiceDigitize   = "digitize"
	ServiceForecast   = "forecast"
	ServiceChat       = "chat"
	ServiceSimilarity = "similarity"
	ServiceSummarize  = "summarize"
	ServiceExtract    = "extract"
	ServiceTranslate  = "translate"
)

const (
	DirPerm  = 0755
	FilePerm = 0644
)

// Ulimit configuration constants.
const (
	MinNofileLimit        = 134217728
	NofileFieldCount      = 4
	MemlockConfFile       = "/etc/security/limits.d/memlock.conf"
	NofileConfFile        = "/etc/security/limits.conf"
	MemlockConfContent    = "@sentient - memlock unlimited\n"
	NofileConfTemplate    = "@sentient hard nofile %d\n"
	SentientGroupName     = "sentient"
	ExpectedMemlockConfig = "@sentient - memlock unlimited"
	ExpectedNofileConfig  = "@sentient hard nofile 134217728"
)

const (
	PercentageDivisor = 100.0
)

// DefaultBaseDir is the single source of truth for the default base directory.
// Change this constant to update the default directory everywhere in the application.
const DefaultBaseDir = "/var/lib/ai-services"

// DRMClassPath is the sysfs directory exposing DRM (GPU) devices as card<N> entries.
const DRMClassPath = "/sys/class/drm"

// OperatorConfig defines configuration for an operator.
type OperatorConfig struct {
	Name      string
	Package   string
	Namespace string
	Label     string
}

// RequiredOperators defines all operators that need to be installed and ready.
var RequiredOperators = []OperatorConfig{
	{
		Name:      "secondary-scheduler-operator",
		Package:   "openshift-secondary-scheduler-operator",
		Namespace: "openshift-secondary-scheduler-operator",
		Label:     "Secondary Scheduler Operator for Red Hat OpenShift",
	},
	{
		Name:      "openshift-cert-manager-operator",
		Namespace: "cert-manager-operator",
		Label:     "Cert-Manager Operator for Red Hat OpenShift",
	},
	{
		Name:      "servicemeshoperator3",
		Namespace: "openshift-operators",
		Label:     "Red Hat OpenShift Service Mesh 3 Operator",
	},
	{
		Name:      "nfd",
		Namespace: "openshift-nfd",
		Label:     "Node Feature Discovery Operator",
	},
	{
		Name:      "rhods-operator",
		Namespace: "redhat-ods-operator",
		Label:     "Red Hat OpenShift AI Operator",
	},
	{
		Name:      "spyre-operator",
		Namespace: "spyre-operator",
		Label:     "IBM Spyre Operator",
	},
}

type ValidationLevel int

const (
	ValidationLevelWarning ValidationLevel = iota
	ValidationLevelError
	ValidationLevelCritical // Critical failures require immediate exit
)

// HealthStatus represents the type for Container Health status.
type HealthStatus string

const (
	Ready    HealthStatus = "healthy"
	Starting HealthStatus = "starting"
	NotReady HealthStatus = "unhealthy"
)

const (
	// PodmanAuthSecret represents podman auth secret name.
	PodmanAuthSecret = "podman-auth-secret"
	// CatalogAuthSecret is the secret holding the catalog auth settings shared by every service on
	// a worker (Podman) or in an application namespace (OpenShift). Service pods read it through
	// envFrom, so each key is an environment variable name. It has no pod label, so uninstall
	// removes it by name.
	CatalogAuthSecret = "catalog-auth"
	// VolumeLabel represents the volume name associated with Pod.
	VolumeLabel = "ai-services.io/volume"
	// VolumeSkipLabel represents volumes associated with pod should be skipped while deletion.
	VolumeSkipLabel = "ai-services.io/volume-skip-cleanup"
	// SecretLabel represents the secret name associated with Pod.
	SecretLabel = "ai-services.io/secret"
	// SecretSkipLabel represents if secret associated with pod should be skipped while deletion.
	SecretSkipLabel = "ai-services.io/secret-skip-cleanup"
)

const (
	ArgParamCaddyHTTPSPort          = "caddy.httpsPort"
	ArgParamCaddyPrivateIngressPort = "caddy.privateIngressPort"
	ArgParamCaddyFileContent        = "caddy.caddyFileContent"
	ArgParamSSLCertFileContent      = "caddy.sslCertContent"
	ArgParamSSLKeyFileContent       = "caddy.sslKeyContent"
)

const (
	CaddyAdminInternalPort = "2019/"
)

const (
	TokenFlag              = "token"
	GatewayFingerprintFlag = "gateway-fingerprint"
	BaseDirFlag            = "basedir"
	HTTPSPortFlag          = "https-port"
	PrivateIngressPortFlag = "private-ingress-port"
	DomainNameFlag         = "domain-name"
	SSLCertFlag            = "ssl-cert"
	SSLKeyFlag             = "ssl-key"
	AddHostFlag            = "add-host"
	SkipLocalWorkerFlag    = "skip-local-worker"
	WorkerGatewayPortFlag  = "workergateway-port"
	TimeoutFlag            = "timeout"
	SkipUpgradeFlag        = "skip-upgrade"

	ResetPasswordFlag   = "reset-password"
	ResetPodmanAuthFlag = "reset-podman-auth"
	ResetSSLCertFlag    = "reset-certificate"
)
