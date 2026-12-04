import { api } from "@/api/axios";
import { CONNECTORS_ENDPOINTS } from "@/constants/api-endpoints.constants";
import { DEPLOYMENT_STATUS } from "@/constants/app.constants";
import { normalizeApiPath } from "@/utils/apiPath";
import type {
  ConnectorParamsSchema,
  ConnectorType,
  CreateDatasourceRequest,
  CreateDatasourceResponse,
  DataSourceConnectorApiResponse,
  DataSourceConnectorsListResponse,
  DataSourceDetailResponse,
  DatasourceDataResponse,
  UpdateDataSourceAuthRequest,
} from "@/types/api.types";
import type { DataSourceConnectorRow } from "@/components/DataSourceConnectorsTable/types";

export async function deleteDataSourceConnector(id: string): Promise<void> {
  await api.delete(CONNECTORS_ENDPOINTS.DELETE_CONNECTOR(id));
}

export function transformConnectorToRow(
  connector: DataSourceConnectorApiResponse,
): DataSourceConnectorRow {
  return {
    id: connector.id,
    name: connector.name,
    status: connector.status,
    type: connector.provider.name,
    services: connector.connected_services,
    // Suppress the message column for healthy connectors — no warning to show.
    messages:
      connector.status === DEPLOYMENT_STATUS.CONNECTED
        ? ""
        : (connector.message ?? ""),
    actions: "actions",
  };
}

export async function fetchDataSourceConnectors(
  page = 1,
  pageSize = 20,
  status?: string,
  search?: string,
  options?: { signal?: AbortSignal },
  serviceType?: string,
): Promise<DataSourceConnectorsListResponse> {
  const params: Record<string, string | number> = {
    page,
    page_size: pageSize,
  };
  if (status) {
    params.status = status;
  }
  if (search) {
    params.q = search;
  }
  if (serviceType) {
    params.service_type = serviceType;
  }
  const res = await api.get<DataSourceConnectorsListResponse>(
    CONNECTORS_ENDPOINTS.LIST_CONNECTORS,
    { params, ...options },
  );
  return res.data;
}

// Fetches every connector page; serviceType limits it to providers the catalog service supports
export async function fetchAllDataSourceConnectors({
  search,
  serviceType,
}: { search?: string; serviceType?: string } = {}): Promise<
  DataSourceConnectorApiResponse[]
> {
  let currentPage = 1;
  let hasNext = true;
  const allData: DataSourceConnectorApiResponse[] = [];

  while (hasNext) {
    const response = await fetchDataSourceConnectors(
      currentPage,
      100,
      undefined,
      search,
      undefined,
      serviceType,
    );
    allData.push(...response.data);
    hasNext = response.pagination?.has_next ?? false;
    currentPage++;
  }

  return allData;
}

// Loads the option list of a schema field from its x-datasource-data URL
export async function fetchDatasourceData(
  url: string,
  options?: { signal?: AbortSignal },
): Promise<DatasourceDataResponse> {
  const res = await api.get<DatasourceDataResponse>(normalizeApiPath(url), {
    ...options,
  });
  return res.data;
}

// ---------------------------------------------------------------------------
// Fetch all datasource connector types
// ---------------------------------------------------------------------------

export async function fetchConnectorTypes(): Promise<ConnectorType[]> {
  const res = await api.get<ConnectorType[]>(
    CONNECTORS_ENDPOINTS.GET_CONNECTOR_TYPES,
    {
      params: { type: "datasource" },
    },
  );
  return res.data;
}

// ---------------------------------------------------------------------------
// Fetch the JSON-Schema params for a specific connector provider
// ---------------------------------------------------------------------------

export async function fetchConnectorParams(
  connectorId: string,
): Promise<ConnectorParamsSchema> {
  const res = await api.get<ConnectorParamsSchema>(
    CONNECTORS_ENDPOINTS.GET_CONNECTOR_PARAMS(connectorId),
  );
  return res.data;
}

// ---------------------------------------------------------------------------
// Create a new datasource connector
// ---------------------------------------------------------------------------

export async function createDataSourceConnector(
  payload: CreateDatasourceRequest,
): Promise<CreateDatasourceResponse> {
  const res = await api.post<CreateDatasourceResponse>(
    CONNECTORS_ENDPOINTS.CREATE_DATASOURCE,
    payload,
  );
  return res.data;
}

// ---------------------------------------------------------------------------
// Fetch a single datasource connector by id
// ---------------------------------------------------------------------------

export async function fetchDataSourceById(
  id: string,
): Promise<DataSourceDetailResponse> {
  const res = await api.get<DataSourceDetailResponse>(
    CONNECTORS_ENDPOINTS.GET_DATASOURCE(id),
  );
  return res.data;
}

// ---------------------------------------------------------------------------
// Update authentication key for a datasource connector
// ---------------------------------------------------------------------------

export async function updateDataSourceAuth(
  id: string,
  payload: UpdateDataSourceAuthRequest,
): Promise<void> {
  await api.put(CONNECTORS_ENDPOINTS.UPDATE_DATASOURCE(id), payload);
}
