// Package constants holds constants shared across the worker sub-packages
// (deploy, join, uninstall, gateway, etc.) to avoid duplication.
package constants

const (
	// LocalWorkerName is the sentinel value used when no remote worker is specified.
	// It means "deploy on this machine using the local runtime".
	LocalWorkerName = "Local"

	// WorkerProxyLabel is the pod label set by deploy.Setup; used by deploy (idempotency) and uninstall (lookup).
	WorkerProxyLabel = "ai-services.io/component=proxy"

	// WorkerPodLabel is the pod label set to identify worker pod deployed or not.
	WorkerPodLabel = "ai-services.io/component=worker"

	// CatalogBackendPodLabel is the label key used to identify the catalog-backend pod on OpenShift.
	CatalogBackendPodLabel = "ai-services.io/component"
	// CatalogBackendPodLabelValue is the label value for the catalog-backend pod.
	CatalogBackendPodLabelValue = "catalog-backend"

	// WorkerDataSubDir is the on-disk subtree written by deploy.Setup; removed by uninstall.
	WorkerDataSubDir = "worker"

	WorkerAppName = "ai-services"
	// WorkerAppTemplate is the app name passed to the template provider.
	// Resolves to assets/worker/<runtime>/templates/.
	WorkerAppTemplate     = "worker"
	WorkerHelmReleaseName = "ai-services-worker"
	// WorkerTLSDir is the mount path inside the worker container where mTLS
	// credentials are stored. Backed by the worker-tls Podman PVC; the path is
	// container-internal and must not overlap with the ai-services-data hostPath
	// bind mount. Single source of truth shared between the join, deploy, and
	// uninstall packages.
	WorkerTLSDir = "/data/worker-tls"

	// WorkerTLSDirEnv overrides WorkerTLSDir when set (local development only,
	// e.g. running the worker natively on macOS where /data is read-only).
	WorkerTLSDirEnv = "WORKER_TLS_DIR"

	// GatewayPKIDir is the mount path inside the catalog container where gateway
	// PKI files (CA key/cert, server key/cert) are persisted. Backed by the
	// gateway-pki podman PVC. Single source of truth shared between gateway and
	// the catalog pod template.
	GatewayPKIDir = "/data/gateway-pki"

	// GatewayPKIDirEnv overrides GatewayPKIDir when set (local development only).
	GatewayPKIDirEnv = "GATEWAY_PKI_DIR"

	// WorkerCaddyPodName is the name of the Caddy reverse-proxy pod.
	WorkerCaddyPodName = WorkerAppName + "--caddy"

	// OpenShiftCaddyName is the name of the Caddy Deployment, Service and Route on OpenShift, in
	// both the catalog and the worker release. The namespace already scopes it to the app.
	OpenShiftCaddyName = "caddy"

	// WorkerPodName is the name of the Pod running the worker gRPC stream service.
	WorkerPodName = "ai-services--worker"

	// BaseDirEnvVar is injected into the Caddy container at deploy time; read back by uninstall.
	BaseDirEnvVar = "AI_SERVICES_BASE_DIR"

	// WorkerMTLSSecretName is the name of the Podman secret that holds the
	// AES-256 mTLS encryption key for the worker node.
	WorkerMTLSSecretName = "worker-mtls-encryption-secret"

	// WorkerMTLSKeyPath is where the worker Caddy pod mounts the AES key that decrypts tls.key.
	WorkerMTLSKeyPath = "/etc/secret/" + WorkerMTLSSecretName + "/mtls-encryption-key"

	// LiteLLMIngressRouteID is the Caddy @id of the control-plane route that exposes LiteLLM to
	// remote workers: service -> worker Caddy egress :8080 -> mTLS -> CP Caddy ingress :9443 -> LiteLLM.
	LiteLLMIngressRouteID = "litellm"
	// LiteLLMEgressRouteID is the Caddy @id of the worker-side route.
	LiteLLMEgressRouteID = "litellm--egress"
	// LiteLLMPathPrefix is the URL prefix both LiteLLM routes match. The CP ingress strips it and
	// the worker egress keeps it.
	LiteLLMPathPrefix = "/litellm"

	// CatalogIngressRouteID is the Caddy @id of the control-plane route that exposes the
	// catalog's service-auth endpoints (JWKS, code exchange, service-credential token) to remote
	// workers: service -> worker Caddy egress :8080 -> mTLS -> CP Caddy ingress :9443 -> catalog.
	CatalogIngressRouteID = "catalog"
	// CatalogEgressRouteID is the Caddy @id of the worker-side route.
	CatalogEgressRouteID = "catalog--egress"
	// CatalogPathPrefix is the URL prefix both catalog routes match. The CP ingress
	// strips it and the worker egress keeps it.
	CatalogPathPrefix = "/catalog"

	// MetaKeyBaseDir is the worker metadata key sent during Register and stored in worker.metadata JSON.
	MetaKeyBaseDir = "baseDir"

	// MetaKeyDomainSuffix is the worker metadata key for the worker's own DOMAIN_SUFFIX.
	// Sent at Register time so the gateway can embed the worker's dial hostname
	// (<workerName>.<domainSuffix>) as a SAN in the worker's certificate. Podman workers only.
	MetaKeyDomainSuffix = "domainSuffix"

	// MetaKeyClusterHost is the worker metadata key for the host of the worker's own Caddy
	// Route, as assigned by the cluster. An OpenShift worker reads it from its Route and reports it
	// at Register time; the gateway embeds it as the SAN of the worker's certificate and the control
	// plane dials it, using it as the SNI. Empty for a worker without Caddy.
	MetaKeyClusterHost = "clusterHost"

	// IngressLabelSuffix is appended to a worker name when the name is used as
	// the first label of a Podman worker's private ingress host, <label>.<domain suffix>.
	IngressLabelSuffix = "-ingress"

	// MetaKeyNamespace is the worker metadata key for the namespace an OpenShift worker, and so its
	// Caddy Service, runs in. Services on the worker's cluster reach that Caddy at
	// caddy.<namespace>.svc.cluster.local. Empty for a worker without Caddy.
	MetaKeyNamespace = "namespace"

	// MetaKeyPrivateIngressPort is the worker metadata key for the worker's private ingress port.
	MetaKeyPrivateIngressPort = "privateIngressPort"

	// WorkerGatewayPort is the default port used by the catalog gRPC worker gateway.
	WorkerGatewayPort = 9191

	// OpenShiftRoutePort is the port used by OpenShift passthrough routes.
	// All OpenShift routes (including the worker-gateway passthrough route) are
	// always reachable on port 443 via the cluster ingress router.
	OpenShiftRoutePort = 443

	// ArgParamWorkerToken, ArgParamWorkerGatewayAddr, ArgParamWorkerGatewayFingerprint,
	// ArgParamWorkerPodmanURI, and ArgParamWorkerAuthFile are template
	// value-override keys used when deploying worker pods.
	ArgParamWorkerToken              = "worker.token"
	ArgParamWorkerGatewayAddr        = "worker.gatewayAddr"
	ArgParamWorkerGatewayFingerprint = "worker.gatewayFingerprint"
	ArgParamCaddyEnabled             = "caddy.enabled"
	ArgParamWorkerPodmanURI          = "worker.podman.uri"
	ArgParamWorkerAuthFile           = "worker.podman.authFileContent"

	// ArgParamWorkerHostPathVFIO, ArgParamWorkerHostPathIOMMUGroups and ArgParamWorkerHostPathDRM
	// toggle the accelerator-related host paths mounted into the worker pod. Each is "true" only
	// when the path exists on the host.
	ArgParamWorkerHostPathVFIO        = "worker.hostPaths.vfio"
	ArgParamWorkerHostPathIOMMUGroups = "worker.hostPaths.iommuGroups"
	ArgParamWorkerHostPathDRM         = "worker.hostPaths.drm"

	// WorkerGatewayName is the DNS name used by the catalog worker gateway route.
	WorkerGatewayName = "catalog-worker-gateway"

	// PodmanGatewayPodName is the Podman catalog pod DNS name embedded in the
	// auto-generated gateway server certificate.
	PodmanGatewayPodName = "ai-services--catalog"

	// OpenShiftCatalogPodName is the pod name prefix used by the catalog-backend
	// Deployment on OpenShift.
	OpenShiftCatalogPodName = "catalog-backend"
	CaddyCertSecretName     = "caddy-cert-secret"

	// LocalWorkerEnvVar is the environment variable name that enables local-worker mode.
	LocalWorkerEnvVar = "LOCAL_WORKER"

	// MTLSEncryptionKeyEnv is the environment variable that holds the AES-256 key used to
	// encrypt mTLS private key files at rest (gateway CA key, server key, worker client key).
	// Sourced from the catalog-mtls-encryption-secret Podman/OpenShift secret at runtime.
	MTLSEncryptionKeyEnv = "MTLS_ENCRYPTION_KEY"
)

const (
	// WorkerJoinErr is the error log message emitted by the worker container when it fails to establish a gRPC stream connection to the gateway.
	WorkerJoinErr = "failed to join the worker"
	// WorkerJoinSuccess is the log message emitted by the worker container once the gRPC CommandStream is open.
	WorkerJoinSuccess = "Opening CommandStream for worker"
)
