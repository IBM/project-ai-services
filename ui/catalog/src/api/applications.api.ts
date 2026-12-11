import { calculateUptime } from "@/utils/time";
import { dedupe } from "@/utils/requestManager";
import { api } from "@/api/axios";
import { fetchCatalogModelsByUrl } from "@/api/models.api";
import {
  hasProviderSchema,
  isModelProvider,
  toModelOptions,
} from "@/components/DeployFlow/Shared/utils/modelComponent";
import {
  DIGITAL_ASSISTANTS_ENDPOINTS,
  APPLICATION_ENDPOINTS,
  SERVICE_ENDPOINTS,
} from "@/constants/api-endpoints.constants";
import { normalizeApiPath } from "@/utils/apiPath";
import { WORKER_RUNTIME_LABELS } from "@/constants/app.constants";
import type {
  ArchitectureSummary,
  ServiceSummary,
  ArchitectureDetailsResponse,
  DeployOptionsResponse,
  ApplicationListResponse,
  Application,
  FetchApplicationsParams,
  PaginationMetadata,
  DeleteApplicationResponse,
  DeployApplicationResponse,
  ResourcesResponse,
  UsedResourcesResponse,
  Service,
  ServiceDeployOptions,
  DeployOptions,
  Provider,
  ProviderSchema,
  ModelOption,
  DeploymentPayload,
  ApplicationDatasourceApiItem,
  ApplicationDatasourcesListResponse,
  ConnectDatasourceError,
  ConnectDatasourcesResponse,
} from "@/types/api.types";
import type { DigitalAssistantRow } from "@/pages/DigitalAssistants/types";
import type { DeployedServicesRow } from "@/components/DeployedServicesTable/types";
import type { ApplicationDatasourceRow } from "@/components/DeploymentDetails/components/ApplicationDatasourcesTable/types";

// Fetches the list of available digital assistant architectures
export async function fetchArchitectures(): Promise<ArchitectureSummary[]> {
  const response = await api.get<ArchitectureSummary[]>(
    DIGITAL_ASSISTANTS_ENDPOINTS.LIST_ARCHITECTURES,
  );
  return response.data;
}

// Fetches the list of available services
export async function fetchServices(): Promise<ServiceSummary[]> {
  const response = await api.get<ServiceSummary[]>(
    DIGITAL_ASSISTANTS_ENDPOINTS.LIST_SERVICES,
  );
  return response.data;
}

// Fetches detailed information for a specific architecture by ID
export async function fetchArchitectureDetails(
  architectureId: string,
): Promise<ArchitectureDetailsResponse> {
  const response = await api.get<ArchitectureDetailsResponse>(
    DIGITAL_ASSISTANTS_ENDPOINTS.ARCHITECTURE_DETAILS(architectureId),
  );
  return response.data;
}

// Fetches details about a specific service
export async function fetchServiceDetails(serviceId: string): Promise<Service> {
  const response = await api.get<Service>(
    SERVICE_ENDPOINTS.GET_SERVICE_DETAILS(serviceId),
  );
  return response.data;
}

// Fetches deployment options for a specific architecture
export async function fetchDeployOptions(
  architectureId: string,
  runtime?: string,
): Promise<DeployOptionsResponse> {
  const response = await api.get<DeployOptionsResponse>(
    DIGITAL_ASSISTANTS_ENDPOINTS.DEPLOY_OPTIONS(architectureId),
    { params: runtime ? { runtime } : undefined },
  );
  return response.data;
}

// Fetches deploy options for a specific service
export async function fetchServiceDeployOptions(
  serviceId: string,
  runtime?: string,
): Promise<ServiceDeployOptions> {
  const response = await api.get<ServiceDeployOptions>(
    SERVICE_ENDPOINTS.GET_SERVICE_DEPLOY_OPTIONS(serviceId),
    { params: runtime ? { runtime } : undefined },
  );
  return response.data;
}

// Fetches deploy options for digital assistant (all services)
export async function fetchDigitalAssistantDeployOptions(): Promise<DeployOptions> {
  const response = await api.get<DeployOptions>(
    DIGITAL_ASSISTANTS_ENDPOINTS.DIGITAL_ASSISTANT_DEPLOY_OPTIONS,
  );
  return response.data;
}

// Fetches a service-level schema from a direct URL path declared in deployOptions.schema.
// Normalises the path by stripping the API_BASE_URL prefix if present, since axios
// already sets baseURL and would double-prefix it otherwise.
// Trailing slash on API_BASE_URL is stripped before comparison so both "/api/v1"
// and "/api/v1/" produce the same base and correctly normalise the path.
export async function fetchServiceSchemaParams(
  schemaPath: string,
): Promise<ProviderSchema> {
  const response = await api.get<ProviderSchema>(normalizeApiPath(schemaPath));
  return response.data;
}

// Fetches provider schema parameters for a component provider
export async function fetchProviderSchema(
  componentType: string,
  providerId: string,
  runtime?: string,
): Promise<ProviderSchema> {
  const response = await api.get<ProviderSchema>(
    SERVICE_ENDPOINTS.GET_COMPONENT_PROVIDER_PARAMS(componentType, providerId),
    { params: runtime ? { runtime } : undefined },
  );
  return response.data;
}

// Fetches the models of a Model Management provider from its `models.url` link.
// Model providers do not expose their models through the schema API.
export async function fetchProviderModels(
  provider: Pick<Provider, "id" | "name" | "models">,
): Promise<ModelOption[]> {
  const url = provider.models?.url;
  if (!url) {
    throw new Error(`Provider "${provider.id}" has no models link`);
  }
  // Every provider of a component type shares one URL, so concurrent calls share one request.
  const models = await dedupe(`catalogModels:${url}`, () =>
    fetchCatalogModelsByUrl(url),
  );
  return toModelOptions(models, provider);
}

// Fetches component models with schemas for any component type
export async function fetchComponentModelsWithSchemas(
  serviceId: string,
  componentType: string,
  setProviderSchema?: (
    serviceId: string,
    componentType: string,
    providerId: string,
    schema: ProviderSchema,
  ) => void,
  deployOptions?: ServiceDeployOptions,
  runtime?: string,
): Promise<ModelOption[]> {
  const options =
    deployOptions || (await fetchServiceDeployOptions(serviceId, runtime));

  const component = options.components.find((c) => c.type === componentType);

  if (!component || !component.providers) {
    return [];
  }

  const modelOptionsPromises = component.providers.map(async (provider) => {
    // Model Management providers: models come from `models.url`. The schema API is
    // only called when the provider declares a schema (credentials and similar).
    if (isModelProvider(component, provider)) {
      const [modelOptions] = await Promise.all([
        fetchProviderModels(provider),
        hasProviderSchema(provider)
          ? fetchProviderSchema(componentType, provider.id, runtime).then(
              (schema) =>
                setProviderSchema?.(
                  serviceId,
                  componentType,
                  provider.id,
                  schema,
                ),
            )
          : undefined,
      ]);
      return modelOptions;
    }

    // Other providers have no model list. A declared schema (credentials and
    // similar) is still fetched and cached.
    if (provider.schema) {
      const schema = await fetchProviderSchema(
        componentType,
        provider.id,
        runtime,
      );

      if (setProviderSchema) {
        setProviderSchema(serviceId, componentType, provider.id, schema);
      }
    }

    return [];
  });

  const allOptionsArrays = await Promise.all(modelOptionsPromises);
  return allOptionsArrays.flat();
}

// Fetches a list of deployed applications with optional filtering parameters
export async function fetchApplications(
  params: FetchApplicationsParams = {},
  search?: string,
  options?: { signal?: AbortSignal },
): Promise<ApplicationListResponse> {
  const queryParams: Record<string, string | number> = {
    deployment_type: "architectures",
    ...params,
  };
  if (search) {
    queryParams.q = search;
  }
  const response = await api.get<ApplicationListResponse>(
    APPLICATION_ENDPOINTS.GET_APPLICATIONS,
    { params: queryParams, ...options },
  );
  return response.data;
}

// Fetches all applications across all pages — used for CSV export
export async function fetchAllApplications(
  catalogId?: string,
  search?: string,
): Promise<Application[]> {
  let currentPage = 1;
  let hasNext = true;
  const allData: Application[] = [];

  while (hasNext) {
    const response = await fetchApplications(
      { page: currentPage, page_size: 100, catalog_id: catalogId },
      search,
    );
    allData.push(...response.data);
    hasNext = response.pagination?.has_next ?? false;
    currentPage++;
  }

  return allData;
}

// Fetches detailed information for a specific application by ID
export async function fetchApplicationById(id: string): Promise<Application> {
  const response = await api.get<Application>(
    APPLICATION_ENDPOINTS.GET_APPLICATION_DETAILS(id),
  );
  return response.data;
}

// Deploys a new application with the provided configuration payload
export async function deployApplication(
  payload: DeploymentPayload,
): Promise<DeployApplicationResponse> {
  const response = await api.post<DeployApplicationResponse>(
    APPLICATION_ENDPOINTS.GET_APPLICATIONS,
    payload,
  );
  return response.data;
}

// Deletes an application by ID
export async function deleteApplication(
  id: string,
): Promise<DeleteApplicationResponse> {
  const response = await api.delete<DeleteApplicationResponse>(
    APPLICATION_ENDPOINTS.DELETE_APPLICATION(id),
  );
  return response.data;
}

// Fetches the CPU, memory and accelerator consumption of an application
export async function fetchApplicationResources(
  id: string,
  options?: { signal?: AbortSignal },
): Promise<UsedResourcesResponse> {
  const response = await api.get<UsedResourcesResponse>(
    APPLICATION_ENDPOINTS.GET_APPLICATION_RESOURCES(id),
    { signal: options?.signal },
  );
  return response.data;
}

// Fetches available resources for deployments.
// Pass workerName to query a specific remote worker; omit for the local runtime.
export async function fetchResources(
  workerName?: string,
): Promise<ResourcesResponse> {
  const response = await api.get<ResourcesResponse>(
    DIGITAL_ASSISTANTS_ENDPOINTS.RESOURCES,
    { params: workerName ? { worker: workerName } : undefined },
  );
  return response.data;
}

export { calculateUptime } from "@/utils/time";

// Transforms an Application object into a DigitalAssistantRow format for display
export function transformApplicationToRow(
  app: Application,
): DigitalAssistantRow {
  const services = app.services ?? [];

  return {
    id: app.id,
    name: app.name,
    status: app.status as DigitalAssistantRow["status"],
    type: app.type,
    uptime: calculateUptime(app.created_at),
    workerResource: app.worker?.name ?? "",
    workerType:
      WORKER_RUNTIME_LABELS[app.worker?.runtime_type ?? ""]?.short ??
      app.worker?.runtime_type ??
      "",
    messages: app.status === "Running" ? "" : app.message || "",
    actions: "actions",
    children: services.map((service) => ({
      id: service.id,
      name: `${service.type} (service)`,
      status: service.status as DigitalAssistantRow["status"],
      uptime: "",
      workerResource: "",
      workerType: "",
      messages: "",
      actions: "actions",
    })),
  };
}

// Transforms an Application object into a DeployedServicesRow for the services table
export function transformDeployedServiceToRow(
  app: Application,
): DeployedServicesRow {
  return {
    id: app.id,
    name: app.name,
    status: app.status as DeployedServicesRow["status"],
    type: app.type,
    uptime: calculateUptime(app.created_at),
    workerResource: app.worker?.name ?? "",
    workerType:
      WORKER_RUNTIME_LABELS[app.worker?.runtime_type ?? ""]?.short ??
      app.worker?.runtime_type ??
      "",
    service: app.type || "",
    messages: app.message || "",
    actions: "actions",
  };
}

// Fetches a single page of deployed services (deployment_type=services)
export async function fetchDeployedServicesPage(
  params: {
    page: number;
    pageSize: number;
    catalogId?: string;
  },
  search?: string,
  options?: { signal?: AbortSignal },
): Promise<{ data: Application[]; pagination: PaginationMetadata }> {
  const response = await api.get<ApplicationListResponse>(
    APPLICATION_ENDPOINTS.GET_APPLICATIONS,
    {
      params: {
        deployment_type: "services",
        page: params.page,
        page_size: params.pageSize,
        ...(params.catalogId ? { catalog_id: params.catalogId } : {}),
        ...(search ? { q: search } : {}),
      },
      ...options,
    },
  );
  return {
    data: response.data.data,
    pagination: response.data.pagination,
  };
}

// Fetches all deployed services across all pages — used for CSV export
export async function fetchAllDeployedServices(
  catalogId?: string,
  search?: string,
): Promise<Application[]> {
  let currentPage = 1;
  let hasNext = true;
  const allData: Application[] = [];

  while (hasNext) {
    const response = await api.get<ApplicationListResponse>(
      APPLICATION_ENDPOINTS.GET_APPLICATIONS,
      {
        params: {
          deployment_type: "services",
          page: currentPage,
          page_size: 100,
          ...(catalogId ? { catalog_id: catalogId } : {}),
          ...(search ? { q: search } : {}),
        },
      },
    );
    allData.push(...response.data.data);
    hasNext = response.data.pagination?.has_next ?? false;
    currentPage++;
  }

  return allData;
}

// Matches an ISO 8601 date-time string, e.g. 2025-01-15T10:30:00Z
const ISO_TIMESTAMP = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/;

// Formats one service_details value for display in a table cell.
// Only null/undefined/"" are treated as empty; 0 is a real count and is shown as-is.
function formatServiceDetail(value: unknown): string {
  if (value === null || value === undefined || value === "") return "—";
  if (typeof value === "string") {
    // Timestamps are shown as elapsed time, matching the other status tables
    return ISO_TIMESTAMP.test(value) && !Number.isNaN(Date.parse(value))
      ? calculateUptime(value)
      : value;
  }
  if (Array.isArray(value)) return value.map(formatServiceDetail).join(", ");
  if (typeof value === "object") {
    return Object.entries(value)
      .map(([key, entry]) => `${key}: ${formatServiceDetail(entry)}`)
      .join(", ");
  }
  return String(value);
}

// Flattens nested objects into dot-path keys, e.g. { provider: { name } } -> "provider.name"
function flattenToRow(
  value: Record<string, unknown>,
  prefix: string,
  row: Record<string, string>,
): void {
  Object.entries(value).forEach(([key, entry]) => {
    const path = prefix ? `${prefix}.${key}` : key;
    if (entry && typeof entry === "object" && !Array.isArray(entry)) {
      flattenToRow(entry as Record<string, unknown>, path, row);
    } else {
      row[path] = formatServiceDetail(entry);
    }
  });
}

// Transforms an ApplicationDatasourceApiItem into a row keyed by dot path, so a column's key finds its value
// TODO: the list endpoint does not return `service_details` yet (it has top-level `files` and `last_sync`),
// so service columns such as `service_details.total_files` show "—" until the backend adds it.
export function transformDatasourceToRow(
  item: ApplicationDatasourceApiItem,
): ApplicationDatasourceRow {
  const flat: Record<string, string> = {};
  flattenToRow(item as unknown as Record<string, unknown>, "", flat);
  return {
    ...flat,
    id: item.id,
    name: item.name,
    status: item.status,
    message: item.message ?? "",
    actions: "",
  };
}

// Fetches a single page of datasources for a given application
export async function fetchApplicationDatasources(
  applicationId: string,
  page: number,
  pageSize: number,
  search?: string,
  options?: { signal?: AbortSignal },
): Promise<{
  rows: ApplicationDatasourceRow[];
  pagination: PaginationMetadata;
}> {
  const params: Record<string, string | number> = { page, page_size: pageSize };
  if (search) {
    params.q = search;
  }
  const response = await api.get<ApplicationDatasourcesListResponse>(
    APPLICATION_ENDPOINTS.APPLICATION_DATASOURCES(applicationId),
    { params, ...options },
  );
  return {
    rows: response.data.data.map(transformDatasourceToRow),
    pagination: response.data.pagination,
  };
}

// Fetches all datasources for a given application — used for CSV export
export async function fetchAllApplicationDatasources(
  applicationId: string,
  search?: string,
): Promise<ApplicationDatasourceRow[]> {
  let currentPage = 1;
  let hasNext = true;
  const allData: ApplicationDatasourceApiItem[] = [];

  while (hasNext) {
    const params: Record<string, string | number> = {
      page: currentPage,
      page_size: 100,
    };
    if (search) {
      params.q = search;
    }
    const response = await api.get<ApplicationDatasourcesListResponse>(
      APPLICATION_ENDPOINTS.APPLICATION_DATASOURCES(applicationId),
      { params },
    );
    allData.push(...response.data.data);
    hasNext = response.data.pagination?.has_next ?? false;
    currentPage++;
  }

  return allData.map(transformDatasourceToRow);
}

// Connects one or more data connectors to an application
/**
 * Connects one or more datasources to an application.
 *
 * Returns an array of per-datasource errors for any connections that failed
 * (HTTP 207 Multi-Status). An empty array means every datasource connected
 * successfully (HTTP 204 No Content).
 *
 * Throws for network errors or unexpected non-2xx responses.
 */
export async function connectApplicationDatasources(
  applicationId: string,
  datasourceIds: string[],
): Promise<ConnectDatasourceError[]> {
  const response = await api.put<ConnectDatasourcesResponse | null>(
    APPLICATION_ENDPOINTS.APPLICATION_DATASOURCES(applicationId),
    { datasource_ids: datasourceIds },
    // Accept 207 without throwing so we can inspect the body ourselves.
    { validateStatus: (status) => status === 204 || status === 207 },
  );

  // 204 No Content — all succeeded
  if (response.status === 204 || !response.data) return [];

  // 207 Multi-Status — at least one datasource failed
  return response.data.errors ?? [];
}
// Removes a single datasource from an application
export async function removeApplicationDatasource(
  applicationId: string,
  datasourceId: string,
): Promise<void> {
  await api.delete(
    APPLICATION_ENDPOINTS.REMOVE_APPLICATION_DATASOURCE(
      applicationId,
      datasourceId,
    ),
  );
}
