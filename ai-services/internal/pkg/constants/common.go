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

// Exit codes of ModelDownloadScript for failures it recognises. Any other code is hf's own.
// Keep them in sync with the "exit N" statements in the script.
const (
	ModelDownloadExitNoLocalCopy      = 7
	ModelDownloadExitPermissionDenied = 13
	ModelDownloadExitNoSpace          = 28
)

// ModelDownloadScript downloads the model. If the download fails it is NOT blindly retried offline:
// offline mode makes hf return the local directory as-is, which turns a failed or partial
// download into a reported success.
//   - disk full and permission errors are hard failures with their own exit code.
//   - for any other failure (for example no route to the Hub in an air-gapped environment) the
//     offline retry is used only if a complete local copy exists: the directory has files and
//     no hf "*.incomplete" partial files. Otherwise it exits with ModelDownloadExitNoLocalCopy.
//
// The model name is passed as $0. The hf output is kept in /dev/shm (tmpfs) because /tmp is on
// the disk that may be full.
const ModelDownloadScript = `d="/models/$0"
{ hf download "$0" --local-dir "$d"; echo $? > /dev/shm/hf.rc; } 2>&1 | tee /dev/shm/hf.log
[ "$(cat /dev/shm/hf.rc)" = 0 ] && exit 0
if grep -qiE "no space left on device|os error 28" /dev/shm/hf.log; then
  echo "Model download failed: insufficient disk space" >&2; exit 28
fi
if grep -qiE "permission denied|os error 13" /dev/shm/hf.log; then
  echo "Model download failed: permission denied writing to $d" >&2; exit 13
fi
set -- "$0" "$d"/.cache/huggingface/download/*.incomplete
if [ -e "$2" ] || [ -z "$(ls -A "$d" 2>/dev/null | grep -v '^\.')" ]; then
  echo "Model download failed and no complete local copy exists, not using offline mode" >&2; exit 7
fi
echo "hf download failed, retrying in offline mode with the complete local copy" >&2
HF_HUB_OFFLINE=1 hf download "$0" --local-dir "$d"`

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
