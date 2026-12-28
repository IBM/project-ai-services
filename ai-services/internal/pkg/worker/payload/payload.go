// Package payload defines the JSON wire types used as Command.payload and
// CommandResult.data on the gRPC CommandStream between the control plane and
// worker nodes.
//
// Both sides of the stream — runtime/remote (control plane, sender) and
// worker/dispatch (worker node, receiver) — import this package so there is a
// single source of truth for field names and struct layout. Any change here
// automatically applies to both sides.
package payload

// ─── Image ────────────────────────────────────────────────────────────────────

type PullImage struct {
	Image string `json:"image"`
}

// ─── Pod ──────────────────────────────────────────────────────────────────────

type ListPods struct {
	Namespace string              `json:"namespace,omitempty"`
	Filters   map[string][]string `json:"filters"`
}

type CreatePod struct {
	Body []byte            `json:"body"` // raw pod YAML
	Opts map[string]string `json:"opts"`
}

type DeletePod struct {
	ID    string `json:"id"`
	Force *bool  `json:"force,omitempty"`
}

// ─── Generic ──────────────────────────────────────────────────────────────────

// NameOrID is used by any method that takes a single name-or-ID argument.
type NameOrID struct {
	Namespace string `json:"namespace,omitempty"`
	NameOrID  string `json:"nameOrId"`
}

// Name is used by methods that take a plain name (DeleteSecret, DeleteVolume,
// DeletePVCs).
type Name struct {
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// ─── Secret ───────────────────────────────────────────────────────────────────

type ListSecrets struct {
	Namespace string              `json:"namespace,omitempty"`
	Filters   map[string][]string `json:"filters"`
}

// ─── Container ────────────────────────────────────────────────────────────────

type ExecInContainer struct {
	Namespace     string   `json:"namespace,omitempty"`
	PodName       string   `json:"podName"`
	ContainerName string   `json:"containerName"`
	Command       []string `json:"command"`
}

type DownloadModel struct {
	Model string `json:"model"`
}

// CheckModelDownload is the wire payload for COMMAND_TYPE_CHECK_MODEL_DOWNLOAD.
// ContainerID is the ID returned by the COMMAND_TYPE_DOWNLOAD_MODEL command.
// The worker checks the container once and replies immediately with whether it has
// exited, failing the command if the exit code was non-zero. With Abort set it instead
// force-removes the container, which stops a download that is still running.
type CheckModelDownload struct {
	ContainerID string `json:"container_id"`
	Abort       bool   `json:"abort,omitempty"`
}

// ─── Network ──────────────────────────────────────────────────────────────────

type ListRoutes struct {
	Namespace     string `json:"namespace,omitempty"`
	LabelSelector string `json:"labelSelector"`
}

// ─── Caddy proxy management ───────────────────────────────────────────────────

// ProxyRouteOp identifies the specific Caddy operation within a single
// COMMAND_TYPE_PROXY_ROUTE command.
type ProxyRouteOp string

const (
	ProxyRouteOpRegister    ProxyRouteOp = "register"
	ProxyRouteOpUnregister  ProxyRouteOp = "unregister"
	ProxyRouteOpGet         ProxyRouteOp = "get"
	ProxyRouteOpHealthCheck ProxyRouteOp = "health_check"

	// ProxyRouteOpRegisterIngress registers a path-based route on the private mTLS ingress server.
	ProxyRouteOpRegisterIngress ProxyRouteOp = "register_ingress"

	// ProxyRouteOpRegisterEgress registers a plain-HTTP-in, mTLS-out route on the private egress server.
	ProxyRouteOpRegisterEgress ProxyRouteOp = "register_egress"
)

// RouteRule defines an exact (method, path) rule on a private ingress route.
type RouteRule struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// ProxyRoute is the unified payload for COMMAND_TYPE_PROXY_ROUTE.
// Op selects the operation; the remaining fields are populated as needed by
// each op (register uses all route fields; register_ingress uses ID, PathPrefix,
// Upstream and Terminal; register_egress uses ID, PathPrefix, Upstream and the
// TLS fields; unregister/get use only ID; health_check uses none).
type ProxyRoute struct {
	Op                     ProxyRouteOp `json:"op"`
	ID                     string       `json:"id,omitempty"`
	Domain                 string       `json:"domain,omitempty"`
	PathPrefix             string       `json:"path_prefix,omitempty"`
	Upstream               string       `json:"upstream,omitempty"`
	Terminal               bool         `json:"terminal,omitempty"`
	Type                   string       `json:"type,omitempty"`
	AllowedRules           []RouteRule  `json:"allowed_rules,omitempty"`
	ClientCertPath         string       `json:"client_cert_path,omitempty"`
	EncryptedClientKeyPath string       `json:"encrypted_client_key_path,omitempty"`
	SecretFilePath         string       `json:"secret_file_path,omitempty"`
	TrustedCACertPath      string       `json:"trusted_ca_cert_path,omitempty"`
	ServerName             string       `json:"server_name,omitempty"`
}

// Route represents a Caddy reverse-proxy route on a worker node.
type Route struct {
	ID          string // unique route identifier used as @id in Caddy config
	Domain      string // hostname to match (e.g. "service.example.com")
	Upstream    string // backend address (e.g. "10.88.0.5:8080")
	Terminal    bool   // stop route matching after this route
	Type        string // endpoint type label (e.g. "ui", "api")
	ExternalURL string // fully-qualified HTTPS URL built by the worker from its own env

	PathPrefix             string      // URL path prefix to match for private ingress/egress routes
	AllowedRules           []RouteRule // exact (method, path) allow-list for ingress routes
	ClientCertPath         string      // egress: client certificate presented to the upstream
	EncryptedClientKeyPath string      // egress: AES-GCM encrypted client private key
	SecretFilePath         string      // egress: file holding the secret that decrypts the key
	TrustedCACertPath      string      // egress: CA used to verify the upstream
	ServerName             string      // egress: TLS server name to verify the upstream against
}

// ─── HTTP proxy ───────────────────────────────────────────────────────────────

// HTTPProxy is the request payload for COMMAND_TYPE_HTTP_PROXY.
// The control plane sends this; the worker executes the HTTP request locally
// against a pod endpoint and returns an httpproxy.Response.
type HTTPProxy struct {
	Method    string            `json:"method"`
	TargetURL string            `json:"target_url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      []byte            `json:"body,omitempty"`
}

// ─── Helm ─────────────────────────────────────────────────────────────────────

// ChartFile is a single file within a serialised Helm chart, used to transmit
// chart content across process boundaries (e.g. over the gRPC CommandStream).
// Name is the path relative to the chart root (e.g. "Chart.yaml",
// "templates/deployment.yaml"). Data is the raw file content.
type ChartFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// HelmInstall is the wire payload for COMMAND_TYPE_HELM_INSTALL.
// NamespaceLabels, when set, are put on the namespace (created if missing) before Helm installs.
type HelmInstall struct {
	Release         string            `json:"release"`
	Namespace       string            `json:"namespace"`
	NamespaceLabels map[string]string `json:"namespace_labels,omitempty"`
	ChartFiles      []ChartFile       `json:"chart_files"`
	Values          map[string]any    `json:"values"`
	TemplateID      string            `json:"template_id,omitempty"`
	TimeoutSec      int64             `json:"timeout_sec,omitempty"`
}

// HelmRelease identifies a Helm release by name and namespace.
// Used as the wire payload for commands that operate on an existing release
// (COMMAND_TYPE_HELM_UNINSTALL, COMMAND_TYPE_HELM_GET_MANIFEST).
type HelmRelease struct {
	Release   string `json:"release"`
	Namespace string `json:"namespace"`
}

// HelmManifest is the wire response for COMMAND_TYPE_HELM_GET_MANIFEST.
type HelmManifest struct {
	Manifest string `json:"manifest"`
}

// ListCRD is the wire payload for COMMAND_TYPE_LIST_CRD.
// Group, Version, and Kind identify the CRD type to list.
// Namespace scopes the query. LabelKeys filters resources by label key presence.
type ListCRD struct {
	Namespace string   `json:"namespace"`
	Group     string   `json:"group"`
	Version   string   `json:"version"`
	Kind      string   `json:"kind"`
	LabelKeys []string `json:"label_keys,omitempty"`
	// Name restricts the result to the resource with this metadata.name.
	Name string `json:"name,omitempty"`
}

// CRDResource is the wire representation of a single CRD resource returned
// by COMMAND_TYPE_LIST_CRD.
type CRDResource struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
	Ready  bool              `json:"ready,omitempty"`
}

// DeleteNamespace is the wire payload for COMMAND_TYPE_DELETE_NAMESPACE.
type DeleteNamespace struct {
	Name string `json:"name"`
}

// CreateSecret is the wire payload for COMMAND_TYPE_CREATE_SECRET. Data holds secret
// values, so the payload must never be logged.
type CreateSecret struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Data      map[string][]byte `json:"data"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// UpdateSecret is the wire payload for COMMAND_TYPE_UPDATE_SECRET.
type UpdateSecret struct {
	Namespace      string            `json:"namespace"`
	Name           string            `json:"name"`
	DeploymentName string            `json:"deployment_name"`
	Data           map[string][]byte `json:"data"`
}

// CancelCommand is the wire payload for COMMAND_TYPE_CANCEL.
// CommandID is the ID of the previously-dispatched command to abort.
type CancelCommand struct {
	CommandID string `json:"command_id"`
}
