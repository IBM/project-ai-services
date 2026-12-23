package constants

// Catalog path validation constants.
const (
	// MinPathPartsForArchOrService is the minimum number of path parts for architectures and services.
	MinPathPartsForArchOrService = 3
	// MinPathPartsForComponent is the minimum number of path parts for components.
	MinPathPartsForComponent = 4
)

// Catalog type constants.
const (
	// CatalogTypeArchitectures represents the architectures catalog type.
	CatalogTypeArchitectures = "architectures"
	// CatalogTypeServices represents the services catalog type.
	CatalogTypeServices = "services"
	// CatalogTypeComponents represents the components catalog type.
	CatalogTypeComponents = "components"
	// CatalogTypeConnectors represents the connectors catalog type.
	CatalogTypeConnectors = "connectors"
)

// Component category constants, matching the `category` field of a component's metadata.yaml.
const (
	// ComponentCategoryModels marks components that serve a model (llm, embedding, reranker, ...).
	ComponentCategoryModels = "models"
)

// Component param key constants: keys of the params and values maps of a component.
const (
	// ParamKeyModel is the key a component's model is carried under, in its params and in the
	// template values (.Values.model, .Values.<component_type>.model). In the application create
	// request the model is a top-level field of the component, never a param.
	ParamKeyModel = "model"
	// ParamKeyInstanceID is the key that distinguishes a component bound to an existing model
	// instance (instance_id) in the identity used to deduplicate components.
	ParamKeyInstanceID = "instance_id"
	// ParamKeyProfile is the key that distinguishes the hardware profile a model is deployed with
	// in the identity used to deduplicate components.
	ParamKeyProfile = "profile"
)

// Model metadata key constants used when persisting model connector metadata.
const (
	// MetadataKeyComponentType is the metadata key that stores the component type of a model connector.
	MetadataKeyComponentType = "component_type"
	// MetadataKeyModel is the metadata key that stores the model name of a model connector.
	MetadataKeyModel = "model"
	// MetadataKeyProfile is the metadata key that stores the deployment profile of a local model.
	MetadataKeyProfile = "profile"
	// MetadataKeyParams is the metadata key that holds the non-sensitive provider params of a model.
	MetadataKeyParams = "params"
	// MetadataKeyLiteLLM is the metadata key that holds the LiteLLM gateway details of a model.
	MetadataKeyLiteLLM = "litellm"
	// MetadataKeyLiteLLMModelID is the key, nested under MetadataKeyLiteLLM, that stores the model ID
	// LiteLLM assigned on registration.
	MetadataKeyLiteLLMModelID = "model_id"
	// ParamMaxModelLen is the parameter key inside MetadataKeyParams storing maximum model length.
	ParamMaxModelLen = "maxModelLen"
	// ParamMaxBatchSize is the parameter key inside MetadataKeyParams storing maximum batch size.
	ParamMaxBatchSize = "maxBatchSize"
)

const (
	// ConnectorParamsURLFormat takes connector type and provider ID.
	ConnectorParamsURLFormat = "/api/v1/connectors/%s/providers/%s/params"
	// ComponentParamsURLFormat takes component type, provider ID and runtime.
	ComponentParamsURLFormat = "/api/v1/components/%s/providers/%s/params?runtime=%s"
	// CatalogModelsURLFormat takes deployment type and component type; lists the catalog models of
	// that role that a provider of that deployment type serves.
	CatalogModelsURLFormat = "/api/v1/catalog/models?deployment_type=%s&component_type=%s"
	// ModelInstancesURLFormat takes the local and the remote model instance statuses to list. The UI
	// appends the provider_id and model query parameters of its selection.
	ModelInstancesURLFormat = "/api/v1/models?status=%s&status=%s"
)

// Connector type constants.
const (
	// ConnectorTypeDatasource is the catalog connector type shared by all datasource providers.
	ConnectorTypeDatasource = "datasource"
	// ConnectorTypeModels is the connector type for remote model connectors. It is set server-side
	// and separates model connectors from datasource connectors in the shared connectors table.
	ConnectorTypeModels = "models"
)

// Local model component provider ID constants.
// These values must match the component IDs defined in the catalog assets
// (assets/components/<type>/<id>/metadata.yaml).
const (
	// ComponentProviderVLLMCPU is the provider ID for models served by vLLM on CPU.
	ComponentProviderVLLMCPU = "vllm-cpu"
	// ComponentProviderVLLMSpyre is the provider ID for models served by vLLM on Spyre.
	ComponentProviderVLLMSpyre = "vllm-spyre"
)

// Model connector provider ID constants.
// These values must match the connector IDs defined in the catalog assets
// (assets/connectors/models/<id>/metadata.yaml).
const (
	// ConnectorProviderWatsonx is the provider ID for IBM watsonx.ai model connectors.
	ConnectorProviderWatsonx = "watsonx"
	// ConnectorProviderHostedVLLM is the provider ID for hosted vLLM model connectors.
	ConnectorProviderHostedVLLM = "hosted_vllm"
)

// Common model parameter key constants.
const (
	// ParamAPIBase is the parameter key for the model service's base URL (the litellm_params key of
	// the model endpoint). It is the only provider param the platform interprets itself (to derive
	// the /tokenize target); every other param is forwarded to LiteLLM untouched.
	ParamAPIBase = "api_base"
	// ParamAPIKey is the parameter key for the model service's authentication key.
	ParamAPIKey = "api_key"
)

// DeploymentType selects how a model is provisioned.
type DeploymentType string

// Model deployment type constants.
const (
	// DeploymentTypeLocal starts a model pod on a worker and registers a LiteLLM route (async).
	DeploymentTypeLocal DeploymentType = "local"
	// DeploymentTypeRemote registers an externally hosted endpoint as a connector (sync).
	DeploymentTypeRemote DeploymentType = "remote"
)

// Datasource provider ID constants.
// These values must match the connector IDs defined in the catalog assets
// (assets/connectors/datasource/<id>/metadata.yaml).
const (
	// DatasourceProviderObjectStorage is the provider ID for S3-compatible object storage connectors.
	DatasourceProviderObjectStorage = "object_storage"
	// DatasourceProviderFileSystem is the provider ID for SSH/SFTP file system connectors.
	DatasourceProviderFileSystem = "file_system"
	// DatasourceProviderDb2ForI is the provider ID for IBM Db2 for i connectors accessed through Mapepire.
	DatasourceProviderDb2ForI = "db2_for_i"
)

// LiteLLM gateway constants: where the services of an application reach the model gateway.
const (
	// LiteLLMPodName is the name of the gateway pod on Podman, "<CatalogAppName>--litellm" (see
	// assets/catalog/podman/templates/litellm.yaml.tmpl). Services on the local worker reach the
	// gateway by it.
	LiteLLMPodName = CatalogAppName + "--litellm"
	// LiteLLMPort is the port the gateway listens on, litellm.port in assets/catalog/podman/values.yaml.
	LiteLLMPort = "4000"
	// LiteLLMServiceName is the name of the gateway's Kubernetes service on OpenShift. The service
	// lives in the catalog namespace (CatalogAppName), while the services of an application run in
	// their own namespace, so they must reach it by its fully qualified name, LiteLLMServiceHost.
	LiteLLMServiceName = "litellm"
	// LiteLLMServiceHost is the cluster-wide DNS name of the gateway's service on OpenShift.
	LiteLLMServiceHost = LiteLLMServiceName + "." + CatalogAppName + ".svc.cluster.local"
	// LiteLLMEndpointEnvVar holds the URL the catalog backend reaches LiteLLM at.
	LiteLLMEndpointEnvVar = "LITELLM_ENDPOINT"
)

// Catalog name constants.
const (
	// CatalogAppName represents the catalog Helm release name and resource label value.
	CatalogAppName = "ai-services"
	// CatalogModelsNamespace represents the shared namespace where all local models are deployed on OpenShift.
	CatalogModelsNamespace = "ai-services-models"
	// CatalogAppTemplate represents the catalog template name used for loading catalog infrastructure templates.
	CatalogAppTemplate = "catalog"
	// CatalogSecretLabel represents the catalog secret name associated with Catalog Pod.
	CatalogSecretLabel = "ai-services.io/secret"
	// CatalogSecretSkipLabel represents if catalog secret associated with pod should be skipped while deletion.
	CatalogSecretSkipLabel = "ai-services.io/secret-skip-cleanup"
	// CatalogSecretName represents the catalog secret name.
	CatalogSecretName = "catalog-secret"
	// CatalogCertSecretName represents caddy cert secret name.
	CatalogCertSecretName = "caddy-cert-secret"
	// CatalogDBSecretName represents the catalog database secret name used in OpenShift deployments.
	CatalogDBSecretName = "catalog-db-secret"
	// CatalogConnectorSecretName represents the catalog connector encryption key secret name.
	CatalogConnectorSecretName = "catalog-db-encryption-secret"
	// CatalogMTLSSecretName represents the catalog mTLS encryption key secret name.
	CatalogMTLSSecretName = "catalog-mtls-encryption-secret"
	// CatalogAPIServiceName represents the catalog API Kubernetes service name.
	CatalogAPIServiceName = "catalog-api"
	// CatalogDeploymentName represent the catalog deployment name.
	CatalogDeploymentName = "catalog-backend"
	// CatalogAdminUser is the default admin username created during catalog configure.
	CatalogAdminUser = "admin"
	// CatalogAPIRouteID is the Caddy route ID (subdomain) of the catalog backend API.
	CatalogAPIRouteID = "catalog-api"
	// CatalogUIRouteID is the Caddy route ID (subdomain) of the catalog UI.
	CatalogUIRouteID = "catalog-ui"
	// CatalogAPIRouteKey is the routeURLs map key for the catalog backend API URL,
	// populated by caddy.RegisterCatalogRoutes during podman configure.
	CatalogAPIRouteKey = "CATALOG_API_ROUTE"

	// CatalogComponentValue is the ai-services.io/component label value
	// stamped on the catalog pod.
	CatalogComponentValue = "catalog"

	// InstanceSlugKey is the key used for the unique instance slug in template values.
	InstanceSlugKey = "InstanceSlug"
)

// Pagination constants.
const (
	// DefaultPageSize is the default number of items per page.
	DefaultPageSize = 20
	// MaxPageSize is the maximum number of items per page.
	MaxPageSize = 100
	// MinPage is the minimum page number.
	MinPage = 1
)

// Time format constants.
const (
	// RFC3339WithTimezone is the time format for API responses (ISO 8601 with timezone).
	RFC3339WithTimezone = "2006-01-02T15:04:05Z07:00"
)

// Environment variable name constants.
const (
	// DBEncryptionKeyEnv is the environment variable that holds the AES-256 key used to
	// encrypt sensitive connector credential fields at rest.
	DBEncryptionKeyEnv = "DB_ENCRYPTION_KEY"

	// ModelGatewayRouteID is the Caddy route ID (subdomain) of the LiteLLM model gateway.
	ModelGatewayRouteID = "model-gateway"

	// ModelGatewayPublicEndpointEnv is the environment variable that holds the URL under which the
	// model gateway is reachable by consumers of a model. It is reported as the model's endpoint.
	ModelGatewayPublicEndpointEnv = "MODEL_GATEWAY_PUBLIC_ENDPOINT"

	// ModelEndpointTypeExternal is the type of the model endpoint that consumers outside the
	// platform call: the public model gateway.
	ModelEndpointTypeExternal = "external"
)

// Made with Bob
