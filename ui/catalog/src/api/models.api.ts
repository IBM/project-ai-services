import axios from "axios";
import { api } from "@/api/axios";
import { MODEL_MANAGEMENT_ENDPOINTS } from "@/constants/api-endpoints.constants";
import { normalizeApiPath } from "@/utils/apiPath";
import type {
  CatalogModel,
  CreateModelRequest,
  CreateModelResponse,
  FetchModelInstancesParams,
  FetchModelsPageParams,
  CatalogModelDetails,
  GenerateModelKeyResponse,
  ModelDeployment,
  ModelDeploymentDetail,
  ModelDeploymentsListResponse,
  ModelDeployOptions,
  ModelDeployProfile,
  UsedResourcesResponse,
} from "@/types/api.types";
import type { ModelDeploymentRow } from "@/components/ModelsTable/types";
import { formatDateTime } from "@/utils/time";

export async function fetchCatalogModels(): Promise<CatalogModel[]> {
  const response = await api.get<CatalogModel[]>(
    MODEL_MANAGEMENT_ENDPOINTS.GET_CATALOG_MODELS,
  );
  return response.data;
}

// Fetches catalog models from the `models.url` link of a deploy-options provider.
// The link is unfiltered by provider, so callers filter the result by provider id.
export async function fetchCatalogModelsByUrl(
  modelsUrl: string,
): Promise<CatalogModel[]> {
  const response = await api.get<CatalogModel[]>(normalizeApiPath(modelsUrl));
  return response.data;
}

// Fetches one page of already-deployed model instances from the `instances.url` link
// of a deploy-options provider. The link is generic (status filters only), so axios
// appends the component type, paging, search and filter params to its query string.
// The provider is not sent unless a Backend filter is given: the user may pick an
// instance of any backend.
export async function fetchModelInstances(
  instancesUrl: string,
  params: FetchModelInstancesParams,
  options?: { signal?: AbortSignal },
): Promise<ModelDeploymentsListResponse> {
  const queryParams: Record<string, unknown> = {
    component_type: params.componentType,
    page: params.page,
    page_size: params.pageSize,
    ...(params.search ? { q: params.search } : {}),
    ...(params.providerIds?.length ? { provider_id: params.providerIds } : {}),
    ...(params.models?.length ? { model: params.models } : {}),
  };
  const response = await api.get<ModelDeploymentsListResponse>(
    normalizeApiPath(instancesUrl),
    {
      params: queryParams,
      // `indexes: null` serialises arrays as repeated params
      paramsSerializer: { indexes: null },
      signal: options?.signal,
    },
  );
  return response.data;
}

// Fetches a single catalog model by its model identifier (e.g. ibm-granite/granite-3.3-8b-instruct)
export async function fetchCatalogModelDetails(
  id: string,
): Promise<CatalogModelDetails> {
  const response = await api.get<CatalogModelDetails>(
    MODEL_MANAGEMENT_ENDPOINTS.GET_CATALOG_MODEL_DETAILS(id),
  );
  return response.data;
}

// Fetches the hardware profiles (with their resources) a catalog model can be deployed
// with on one provider and runtime. Empty when the provider does not list the model.
export async function fetchModelProfiles(
  modelId: string,
  providerId: string,
  runtime: string,
): Promise<ModelDeployProfile[]> {
  const response = await api.get<ModelDeployOptions>(
    MODEL_MANAGEMENT_ENDPOINTS.GET_CATALOG_MODEL_DEPLOY_OPTIONS(modelId),
    { params: { provider_id: providerId, runtime } },
  );
  return (
    response.data.providers.find((p) => p.id === providerId)?.profiles ?? []
  );
}

// Fetches the inference backends (providers) and resource profiles available for a model
export async function fetchModelDeployOptions(
  modelId: string,
  runtime?: string,
): Promise<ModelDeployOptions> {
  const response = await api.get<ModelDeployOptions>(
    MODEL_MANAGEMENT_ENDPOINTS.GET_CATALOG_MODEL_DEPLOY_OPTIONS(modelId),
    { params: runtime ? { runtime } : undefined },
  );
  return response.data;
}

// ─── Transform ────────────────────────────────────────────────────────────────

export function transformModelDeploymentToRow(
  model: ModelDeployment,
): ModelDeploymentRow {
  return {
    id: model.id,
    name: model.name,
    status: model.status,
    deploymentType: model.deployment_type,
    createdAt: formatDateTime(model.created_at),
    model: model.model,
    componentType: model.component_type.short_name || model.component_type.id,
    backend: model.provider.name,
    workerResource: model.worker?.name ?? "—",
    servicesCount: model.connected_services,
    messages: model.message ?? "",
    actions: "actions",
  };
}

// ─── Data access ──────────────────────────────────────────────────────────────

// Fetches a single page of model deployments (optionally filtered)
export async function fetchModelsPage(
  params: FetchModelsPageParams,
  options?: { signal?: AbortSignal },
): Promise<ModelDeploymentsListResponse> {
  const queryParams: Record<string, unknown> = {
    page: params.page,
    page_size: params.pageSize,
    ...(params.search ? { q: params.search } : {}),
    ...(params.providerIds?.length ? { provider_id: params.providerIds } : {}),
    ...(params.models?.length ? { model: params.models } : {}),
  };
  const response = await api.get<ModelDeploymentsListResponse>(
    MODEL_MANAGEMENT_ENDPOINTS.LIST_MODELS,
    {
      params: queryParams,
      // `indexes: null` serialises arrays as repeated params
      paramsSerializer: { indexes: null },
      signal: options?.signal,
    },
  );
  return response.data;
}

// Fetches all models across all pages — used for CSV export and filter options
export async function fetchAllModels(
  providerIds?: string[],
  models?: string[],
  search?: string,
  options?: { signal?: AbortSignal },
): Promise<ModelDeployment[]> {
  let currentPage = 1;
  let hasNext = true;
  const allData: ModelDeployment[] = [];

  while (hasNext) {
    const { data, pagination } = await fetchModelsPage(
      {
        page: currentPage,
        pageSize: 100,
        providerIds,
        models,
        search,
      },
      options,
    );
    allData.push(...data);
    hasNext = pagination?.has_next ?? false;
    currentPage++;
  }

  return allData;
}

// Deletes a model deployment by ID
export async function deleteModel(id: string): Promise<void> {
  await api.delete(MODEL_MANAGEMENT_ENDPOINTS.DELETE_MODEL(id));
}

// Registers a new model deployment
export async function createModel(
  payload: CreateModelRequest,
): Promise<CreateModelResponse> {
  const response = await api.post<CreateModelResponse>(
    MODEL_MANAGEMENT_ENDPOINTS.CREATE_MODEL,
    payload,
  );
  return response.data;
}

// True when the backend rejected the delete with 409 because services still use the model.
// The axios interceptor wraps errors, so the original AxiosError is on `cause`.
export function isModelInUseError(error: unknown): boolean {
  const cause = (error as { cause?: unknown } | null)?.cause;
  return axios.isAxiosError(cause) && cause.response?.status === 409;
}

// Fetches the detail of a single model deployment by ID
export async function fetchModelDeployment(
  id: string,
): Promise<ModelDeploymentDetail> {
  const response = await api.get<ModelDeploymentDetail>(
    MODEL_MANAGEMENT_ENDPOINTS.GET_MODEL(id),
  );
  return response.data;
}

// Fetches the CPU, memory and accelerator consumption of a model deployment
export async function fetchModelResources(
  id: string,
  options?: { signal?: AbortSignal },
): Promise<UsedResourcesResponse> {
  const response = await api.get<UsedResourcesResponse>(
    MODEL_MANAGEMENT_ENDPOINTS.GET_MODEL_RESOURCES(id),
    { signal: options?.signal },
  );
  return response.data;
}

// Generates a new public key for a model; any existing key is revoked and the new key is returned only once
export async function generateModelKey(
  id: string,
  options?: { signal?: AbortSignal },
): Promise<GenerateModelKeyResponse> {
  const response = await api.post<GenerateModelKeyResponse>(
    MODEL_MANAGEMENT_ENDPOINTS.GENERATE_MODEL_KEY(id),
    undefined,
    { signal: options?.signal },
  );
  return response.data;
}
