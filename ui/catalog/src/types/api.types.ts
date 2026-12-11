export interface ArchitectureSummary {
  id: string;
  name: string;
  description: string;
  certified_by: string;
  services: string[];
}

export interface AboutSectionValue {
  title?: string;
  value?: string;
}

export interface AboutSectionItem {
  title?: string;
  value?: string;
  values?: string[];
  url?: string;
  ctaLabel?: string;
  description?: string;
  image?: {
    source: string;
  };
}

export interface AboutSection {
  title: string;
  values?: (string | AboutSectionValue)[];
  sections?: AboutSectionItem[];
}

export interface CatalogAboutSubSection {
  title: string;
  value: string;
}

export interface CatalogAboutLink {
  label: string;
  url: string;
}

export interface CatalogAboutSection {
  title: string;
  value?: string;
  values?: string[] | CatalogAboutSubSection[];
  sections?: CatalogAboutSection[];
  links?: CatalogAboutLink[];
  ctaLabel?: string;
  url?: string;
  layout?: string;
}

export interface ArchitectureDetailsResponse {
  id: string;
  name: string;
  description: string;
  version: string;
  type: string;
  certified_by: string;
  runtimes: string[];
  global_components: Array<{ type: string }>;
  services: Array<{
    id: string;
    version: string;
    optional?: boolean;
  }>;
  about: AboutSection[];
}

export interface ServiceSummary {
  id: string;
  name: string;
  description: string;
  certified_by: string;
  architectures: string[];
}

/** Link to a model-management API, as returned on a model provider in deploy-options. */
export interface DeployOptionsLink {
  name: string;
  url: string;
}

/**
 * A service's recommended model for a provider, with the hardware profile to deploy it
 * with. `profile` is absent for remote providers. The first entry is the primary.
 */
export interface ModelRecommendation {
  model: string;
  profile?: string;
}

/** Resource requirements as deploy-options and model profiles report them (bytes for memory/storage). */
export interface ResourcesLike {
  cpu?: number;
  memory?: number;
  storage?: number;
  accelerators?: Record<string, number> | null;
}

export interface Provider {
  id: string;
  name: string;
  description: string;
  version: string;
  default?: boolean;
  schema?: string;
  resources?: {
    cpu: number;
    memory: number;
    storage?: number;
    accelerators?: Record<string, number>;
  };
  /** Present only on providers of model-category components. */
  models?: DeployOptionsLink;
  /** Present only on providers of model-category components. */
  instances?: DeployOptionsLink;
  /** Present only on model providers of a service that declares recommendations. */
  recommendations?: ModelRecommendation[];
}

export interface DeployOptionsComponent {
  type: string;
  name: string;
  /** "models" for components that serve a model. Absent for all other components. */
  category?: string;
  providers: Provider[];
}

/** Display copy for a service's data connector screens, declared in its metadata.yaml. All fields are optional. */
export interface DatasourceUiCopy {
  source_card_title?: string;
  source_card_description?: string;
  source_card_connector_tooltip?: string;
  source_card_dataset_heading?: string;
  source_card_dataset_description?: string;
  preferences_card_title?: string;
  preferences_card_description?: string;
  // TODO: remove summary_label_* once the backend provides x-ui-summary-label on the schema fields
  summary_label_retrain_on_new_data?: string;
  summary_label_schedule?: string;
  details_tab_label?: string;
  details_notice_title?: string;
  details_notice_subtitle?: string;
  details_notice_action_label?: string;
}

/** One column of the data connectors table; `key` is a dot path into a row of the list response, e.g. `service_details.total_files` */
export interface DatasourceColumn {
  key: string;
  label: string;
}

/** A service's data connector screens: display copy and the columns of its data connectors table. */
export interface DatasourceUi {
  texts?: DatasourceUiCopy;
  columns?: DatasourceColumn[];
}

/** Data connector policy of a service (deploy options `datasource`), declared in its metadata.yaml. */
export interface DatasourceSettings {
  required: boolean;
  allow_connect?: boolean;
  allow_disconnect?: boolean;
  supported_providers?: string[];
  max_connections?: number;
  ui?: DatasourceUi;
}

export interface DeployOptionsService {
  id: string;
  name: string;
  version: string;
  schema?: string;
  components: DeployOptionsComponent[];
  resources?: {
    cpu: number;
    memory: number;
    storage?: number;
    accelerators?: Record<string, number>;
  };
  accepts_datasource?: boolean;
  datasource?: DatasourceSettings;
}

export interface DeployOptionsResponse {
  id: string;
  name: string;
  version: string;
  global_components: DeployOptionsComponent[];
  services: DeployOptionsService[];
}

export interface ServiceComponent {
  id: string;
  type: string;
  provider: string;
  metadata?: {
    model?: string;
    [key: string]: unknown;
  };
}

export interface ApplicationService {
  id: string;
  type: string;
  version: string;
  status?: string;
  message?: string;
  created_at: string;
  updated_at: string;
  components: ServiceComponent[];
  endpoints: Array<{
    type: string;
    url: string;
  }>;
}

export interface ApplicationWorker {
  id: string;
  name: string;
  runtime_type: string;
}

export interface Application {
  id: string;
  name: string;
  type: string;
  deployment_type: string;
  status: string;
  message: string;
  created_at: string;
  updated_at: string;
  services: ApplicationService[];
  worker?: ApplicationWorker;
}

export interface PaginationMetadata {
  page: number;
  page_size: number;
  total_items: number;
  total_pages: number;
  has_next: boolean;
  has_prev: boolean;
}

export interface ApplicationListResponse {
  data: Application[];
  pagination: PaginationMetadata;
}

export interface FetchApplicationsParams {
  page?: number;
  page_size?: number;
  deployment_type?: "architectures" | "services";
  catalog_id?: string;
}

export interface DeleteApplicationResponse {
  id: string;
  message: string;
  status: string;
}

export interface DeployApplicationResponse {
  id: string;
}

// Available system resources (total and available capacity)
export interface ResourcesResponse {
  cpu: {
    total_cpu: number;
    available_cpu: number;
  };
  memory: {
    total_bytes: number;
    available_bytes: number;
  };
  accelerators: {
    [key: string]: {
      total: number;
      available: number;
    };
  };
}

// Currently consumed resources
export interface UsedResourcesResponse {
  cpu: {
    used_cpu: number;
    total_cpu: number;
  };
  memory: {
    used_bytes: number;
    total_bytes: number;
  };
  accelerators: Record<string, string[]>;
}

export interface ResourceAllocation {
  name: string;
  used: number;
  allocated: number;
  unit: string;
}

export interface AcceleratorCards {
  id: string;
  label: string;
}

export interface DeploymentDetails {
  id: string;
  name: string;
  status: string;
  type: string;
  acceleratorCards?: AcceleratorCards[];
}

export interface DeploymentServiceComponent {
  label: string;
  name?: string;
  model?: string;
  providerName?: string;
}

export interface DeploymentServiceData {
  id: string;
  title: string;
  description: string;
  serviceVersion: string;
  components: DeploymentServiceComponent[];
}

export interface DeployIntegrationEndpoints {
  id: string;
  title: string;
  description: string;
  baseURL: string;
  apiDocumentation: string;
  mcpEndpoint: string;
  interactiveAPIs: string[];
}

export interface ApplicationDetailsApiResponse {
  id: string;
  name: string;
  type: string;
  status: string;
  worker?: ApplicationWorker;
  services: Array<{
    id: string;
    type: string;
    catalog_id: string;
    version: string;
    components?: Array<{
      id?: string;
      name?: string;
      type: string;
      component_type?: { id: string; name: string; short_name: string };
      provider?: {
        id: string;
        name: string;
      };
      metadata?: { model?: string };
    }>;
    /** Remote (connector-backed) models appear here with type "models". */
    connectors?: Array<{
      id: string;
      name: string;
      type: string;
      component_type?: { id: string; name: string; short_name: string };
      provider?: { id: string; name: string };
      metadata?: { model?: string };
      status?: string;
    }>;
    endpoints: Array<{
      type: string;
      url: string;
    }>;
  }>;
}

export interface Service {
  id: string;
  name: string;
  description: string;
  certified_by?: string;
  architectures?: string[];
  standalone?: boolean;
  version?: string;
}

export interface DeployComponent {
  type: string;
  name?: string;
  description?: string;
  /** "models" for components that serve a model. Absent for all other components. */
  category?: string;
  providers: Array<{
    id: string;
    name: string;
    description?: string;
    default?: boolean;
    schema?: string;
    version?: string;
    resources?: {
      cpu?: number;
      memory?: number;
      storage?: number;
      accelerators?: Record<string, number>;
    };
    /** Present only on providers of model-category components. */
    models?: DeployOptionsLink;
    /** Present only on providers of model-category components. */
    instances?: DeployOptionsLink;
    /** Present only on model providers of a service that declares recommendations. */
    recommendations?: ModelRecommendation[];
    [key: string]: unknown;
  }>;
}

export interface DeployOptions {
  version: string;
  global_components: DeployComponent[];
  services: DeployOptionsService[];
}

export interface ServiceDeployOptions {
  id: string;
  name: string;
  description?: string;
  version: string;
  schema?: string;
  components: DeployComponent[];
  resources?: {
    cpu: number;
    memory: number;
    storage?: number;
    accelerators?: Record<string, number>;
  };
  accepts_datasource?: boolean;
  datasource?: DatasourceSettings;
}

/** Schema extension that tells the UI where to load a field's options from. */
export interface DatasourceDataSpec {
  /** Backend URL; may contain {datasource_id} and {<param>} placeholders. */
  url: string;
  /** Maps a URL placeholder to the sibling field whose value it needs. */
  depends_on?: Record<string, string>;
  multiple?: boolean;
}

export interface SchemaProperty {
  type?: string;
  title?: string;
  description?: string;
  default?: unknown;
  format?: string;
  enum?: string[];
  oneOf?: Array<{ const: string; title?: string; description?: string }>;
  pattern?: string;
  minLength?: number;
  maxLength?: number;
  minimum?: number;
  maximum?: number;
  "x-ui-only"?: boolean;
  "x-ui-controls"?: string;
  "x-ui-controlled-by"?: string;
  "x-ui-datasource-param"?: boolean;
  "x-datasource-data"?: DatasourceDataSpec;
  items?: SchemaProperty;
  properties?: Record<string, SchemaProperty | undefined>;
  required?: string[];
}

export interface ProviderSchemaProperty extends SchemaProperty {
  default?: string;
}

export interface JSONSchema {
  $schema?: string;
  type: string;
  properties?: Record<string, SchemaProperty | undefined>;
  required?: string[];
  [key: string]: unknown;
}

export interface ProviderSchema extends JSONSchema {
  properties: {
    model?: ProviderSchemaProperty;
    [key: string]: ProviderSchemaProperty | undefined;
  };
}

export interface ModelOption {
  id: string;
  text: string;
  providerId: string;
  providerName: string;
  /** Model description from the catalog (model providers only). */
  description?: string;
  /** True when the provider reports this as the model it deploys by default. */
  isDefault?: boolean;
}

/**
 * A component of a deployment request. Model components take one of two shapes:
 * a new deployment (provider_id, version, model, params) or an existing instance
 * (instance_id alone). Other components always send provider_id and version.
 */
export interface DeploymentComponent {
  component_type: string;
  provider_id?: string;
  version?: string;
  model?: string;
  instance_id?: string;
  params?: Record<string, unknown>;
}

export interface ConnectorRef {
  id: string;
  type: string;
}

export interface DeploymentService {
  catalog_id: string;
  version: string;
  components: DeploymentComponent[];
  params?: Record<string, unknown>;
  connectors?: ConnectorRef[];
}

export interface ArchitectureDeploymentPayload {
  name: string;
  catalog_id: string;
  version: string;
  services: DeploymentService[];
  worker_name?: string;
}

export interface ServiceDeploymentPayload {
  name: string;
  catalog_id: string;
  version: string;
  deployment_type: "service";
  services: DeploymentService[];
  global_components?: Record<string, string>;
  worker_name?: string;
}

export type DeploymentPayload =
  ArchitectureDeploymentPayload | ServiceDeploymentPayload;

export type ConnectorStatus = "connected" | "offline";

export type WorkerStatus = "pending" | "ready" | "disconnected";
export type WorkerRuntimeType = "unknown" | "podman" | "openshift";

export interface WorkerApiResponse {
  id: string;
  name: string;
  status: WorkerStatus;
  runtime_type: WorkerRuntimeType;
  last_heartbeat?: string;
  registered_at: string;
  updated_at: string;
  metadata?: Record<string, unknown>;
  message?: string;
  application_ids?: string[];
}

export interface WorkerListResponse {
  data: WorkerApiResponse[];
  pagination: PaginationMetadata;
}

export interface WorkerRegisterResponse {
  worker_name: string;
  gateway_address: string;
  gateway_fingerprint: string;
  token: string;
}

export interface ConnectorProvider {
  id: string;
  name: string;
}

export interface DataSourceConnectorApiResponse {
  id: string;
  name: string;
  type: string;
  provider: ConnectorProvider;
  status: ConnectorStatus;
  message: string;
  connected_services: number;
  metadata: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

export interface DataSourceConnectorsListResponse {
  data: DataSourceConnectorApiResponse[];
  pagination: PaginationMetadata;
}

/** Shape returned by GET /api/v1/connectors */
export interface ConnectorTypeProvider {
  id: string;
  name: string;
  description: string;
  schema: string;
}

export interface ConnectorType {
  type: string;
  name: string;
  provider: ConnectorTypeProvider;
}

/** A single `oneOf` option inside a ParamProperty */
export interface ParamPropertyOption {
  const: string | boolean;
  title?: string;
  description?: string;
  "x-ui-warning"?: string;
}

/** A single property inside the JSON-Schema params response */
export interface ParamProperty {
  type?: string;
  title?: string;
  description?: string;
  format?: string;
  default?: string | boolean | number;
  oneOf?: ParamPropertyOption[];
  /** Present on array-type fields — defines allowed enum values */
  items?: {
    type?: string;
    enum?: string[];
  };
  minItems?: number;
  uniqueItems?: boolean;
  /** Bounds for integer/number fields */
  minimum?: number;
  maximum?: number;
  /** Carbon UI extension — the section heading this field belongs to */
  "ui:section"?: string;
  "x-ui-widget"?: string;
  "x-ui-controlled-by"?: string;
  "x-ui-hide-when-checked"?: boolean;
  /** Field is mandatory whenever it is visible, even if not in `required` */
  "x-ui-required-when-visible"?: boolean;
  /** Optional field is always rendered inline instead of behind "Add prefix +" */
  "x-ui-always-visible"?: boolean;
}

/** Section-level information banner definition */
export interface SectionInfoBanner {
  title?: string;
  description: string;
}

/** Full response from GET /api/v1/connectors/datasource/providers/:id/params */
export interface ConnectorParamsSchema {
  $schema?: string;
  type: string;
  additionalProperties?: boolean;
  properties: Record<string, ParamProperty>;
  required?: string[];
  "x-ui-section-info"?: Record<string, SectionInfoBanner>;
}

/** POST /datasources — request body */
export interface CreateDatasourceRequest {
  name: string;
  provider_id: string;
  params: Record<string, string | string[] | boolean | number>;
}

/** POST /datasources — response body */
export interface CreateDatasourceResponse {
  id: string;
}

// Status is forwarded verbatim from the owning service (open vocabulary, e.g.
// Digitize "up to date" or Forecast "TRAINED"); the catalog sets "unknown" when
// the service is unreachable.
export type DatasourceSyncStatus = string;

// Free-form per-service fields forwarded by the catalog; omitted when the service is unreachable.
export type ServiceDetails = Record<string, unknown>;

// Matches backend ApplicationDatasourceItem (GET /applications/:id/datasources).
export interface ApplicationDatasourceApiItem {
  id: string;
  name: string;
  provider: {
    id: string;
    name: string;
  };
  status: DatasourceSyncStatus;
  service_details?: ServiceDetails;
  // Status/phase message from the Digitize pod (omitempty — absent when empty).
  message?: string;
  // Populated when the catalog could not reach the Digitize pod (omitempty — absent on success).
  err_msg?: string;
}

export interface ApplicationDatasourcesListResponse {
  data: ApplicationDatasourceApiItem[];
  pagination: {
    page: number;
    page_size: number;
    total_items: number;
    total_pages: number;
    has_next: boolean;
    has_prev: boolean;
  };
}

/** GET /datasources/:id — application entry inside a connector */
export interface ConnectorApplication {
  id: string;
  name: string;
  catalog_id: string;
  type: string;
  sync_status?: string | null;
  service_details?: ServiceDetails;
  err_msg?: string;
}

/** GET /datasources/:id/data — option list for a datasource-backed schema field */
export interface DatasourceDataResponse {
  datasource_id: string;
  provider: string;
  type: string;
  metadata?: Record<string, unknown>;
  data: string[];
}

/** GET /datasources/:id — full detail response */
export interface DataSourceDetailResponse {
  id: string;
  name: string;
  type: string;
  provider: ConnectorProvider;
  status: ConnectorStatus;
  message?: string;
  metadata: Record<string, unknown>;
  applications: ConnectorApplication[];
  created_at: string;
  updated_at: string;
}

/** PATCH /datasources/:id — update authentication key request */
export interface UpdateDataSourceAuthRequest {
  params: Record<string, string | string[] | boolean>;
}

// Matches backend ConnectDatasourcesResponse (PUT /applications/:id/datasources → 207).
// Each entry describes one datasource that failed to connect.
export interface ConnectDatasourceError {
  datasource_id: string;
  error: string;
}

export interface ConnectDatasourcesResponse {
  errors: ConnectDatasourceError[];
}

// ─── Models API types ─────────────────────────────────────────────────────────

export interface ModelProvider {
  id: string;
  name: string;
}

export interface ModelWorker {
  name: string;
  runtime_type: string;
}

export interface ModelProfile {
  id: string;
  name: string;
  description: string;
}

export interface ModelComponentType {
  id: string;
  name: string;
  short_name: string;
}

export interface CatalogModelProvider {
  id: string;
  name: string;
  deployment_type: "local" | "remote";
  /** True when the model is the one this provider deploys when none is chosen. */
  default_model?: boolean;
}

export interface CatalogModel {
  id: string;
  name: string;
  component_type: ModelComponentType;
  certified_by: string;
  tech_preview?: boolean;
  description: string;
  providers: CatalogModelProvider[];
}

export interface CatalogModelDetails {
  id: string;
  name: string;
  component_type: ModelComponentType;
  certified_by: string;
  tech_preview?: boolean;
  license?: string;
  description: string;
  about?: CatalogAboutSection[];
}

export interface ModelDeployment {
  id: string;
  deployment_type: "local" | "remote";
  name: string;
  component_type: ModelComponentType;
  provider: ModelProvider;
  worker: ModelWorker | null;
  model: string;
  profile?: ModelProfile | null;
  params?: Record<string, unknown>;
  status: string;
  message?: string;
  connected_services: number;
  created_at: string;
  updated_at: string;
}

export interface ModelDeploymentsListResponse {
  data: ModelDeployment[];
  pagination: PaginationMetadata;
}

export interface CreateModelRequest {
  deployment_type: "local" | "remote";
  component_type: string;
  name: string;
  provider_id: string;
  model: string;
  profile?: string;
  worker_name?: string;
  params?: Record<string, unknown>;
}

export interface CreateModelResponse {
  id: string;
}

export interface ModelDeployProfile {
  id: string;
  name: string;
  description?: string;
  default: boolean;
  resources: {
    cpu?: number;
    memory?: number;
    storage?: number;
    accelerators?: Record<string, number> | null;
  };
}

export interface ModelDeployProvider {
  id: string;
  name: string;
  deployment_type: "local" | "remote";
  default: boolean;
  profiles?: ModelDeployProfile[];
  schema?: string;
}

export interface ModelDeployOptions {
  id: string;
  name: string;
  component_type: ModelComponentType;
  providers: ModelDeployProvider[];
}
export interface FetchModelsPageParams {
  page: number;
  pageSize: number;
  /** Provider ids (Backend filter) — matches any of the given values. */
  providerIds?: string[];
  /** Model identifiers (Model filter) — matches any of the given values. */
  models?: string[];
  /** Case-insensitive substring match on the instance name (server-side). */
  search?: string;
}

export interface FetchModelInstancesParams extends FetchModelsPageParams {
  /** Component type whose deployed instances are listed. */
  componentType: string;
}

export interface ModelApplication {
  id: string;
  name: string;
  /** Catalog display name of the application. */
  type: string;
}

export interface ModelEndpoint {
  type: string;
  url: string;
}

export interface ModelDeploymentDetail extends ModelDeployment {
  endpoints?: ModelEndpoint[];
  applications?: ModelApplication[];
}

export interface GenerateModelKeyResponse {
  key: string;
  type: string;
  model: string;
}
