export const AUTH_ENDPOINTS = {
  LOGIN: "/auth/login",
  LOGOUT: "/auth/logout",
  REFRESH: "/auth/refresh",
  ME: "/auth/me",
  AUTHORIZE: "/auth/authorize",
};

export const DIGITAL_ASSISTANTS_ENDPOINTS = {
  LIST_ARCHITECTURES: "/architectures",
  LIST_SERVICES: "/services",
  ARCHITECTURE_DETAILS: (architectureId: string) =>
    `/architectures/${architectureId}`,
  DEPLOY_OPTIONS: (architectureId: string) =>
    `/architectures/${architectureId}/deploy-options`,
  DIGITAL_ASSISTANT_DEPLOY_OPTIONS: "/deploy-options",
  PROVIDER_PARAMS: (componentType: string, providerId: string) =>
    `/components/${componentType}/providers/${providerId}/params`,
  RESOURCES: "/resources",
};

export const SERVICE_ENDPOINTS = {
  GET_SERVICES: "/services",
  GET_SERVICE_DETAILS: (id: string) => `/services/${id}`,
  GET_SERVICE_DEPLOY_OPTIONS: (id: string) => `/services/${id}/deploy-options`,
  GET_SERVICE_PARAMS: (id: string) => `/services/${id}/params`,
  GET_COMPONENT_PROVIDER_PARAMS: (componentType: string, providerId: string) =>
    `/components/${componentType}/providers/${providerId}/params`,
};

export const APPLICATION_ENDPOINTS = {
  GET_APPLICATIONS: "/applications/",
  GET_DEPLOYED_SERVICES: "/applications?deployment_type=services",
  DELETE_APPLICATION: (id: string) => `/applications/${id}`,
  GET_APPLICATION_DETAILS: (id: string) => `/applications/${id}`,
  GET_APPLICATION_RESOURCES: (id: string) => `/applications/${id}/resources`,
  UPDATE_APPLICATION: (id: string) => `/applications/${id}`,
  APPLICATION_DATASOURCES: (id: string) => `/applications/${id}/datasources`,
  REMOVE_APPLICATION_DATASOURCE: (
    applicationId: string,
    datasourceId: string,
  ) => `/applications/${applicationId}/datasources/${datasourceId}`,
};

export const CONNECTORS_ENDPOINTS = {
  LIST_CONNECTORS: "/datasources",
  GET_DATASOURCE: (id: string) => `/datasources/${id}`,
  UPDATE_DATASOURCE: (id: string) => `/datasources/${id}`,
  GET_CONNECTOR: (id: string) => `/connectors/datasources/${id}`,
  DELETE_CONNECTOR: (id: string) => `/datasources/${id}`,
  GET_CONNECTOR_TYPES: "/connectors",
  GET_CONNECTOR_PARAMS: (connectorId: string) =>
    `/connectors/datasource/providers/${connectorId}/params`,
  CREATE_DATASOURCE: "/datasources",
};

export const WORKERS_ENDPOINTS = {
  LIST_WORKERS: "/workers",
  REGISTER_WORKER: "/workers",
  DEREGISTER_WORKER: (id: string) => `/workers/${id}`,
};

export const MODEL_MANAGEMENT_ENDPOINTS = {
  GET_CATALOG_MODELS: "/catalog/models",
  GET_CATALOG_MODEL_DETAILS: (id: string) =>
    `/catalog/models/${encodeURIComponent(id)}`,
  GET_CATALOG_MODEL_DEPLOY_OPTIONS: (id: string) =>
    `/catalog/models/${encodeURIComponent(id)}/deploy-options`,
  LIST_MODELS: "/models",
  CREATE_MODEL: "/models",
  GET_MODEL: (id: string) => `/models/${id}`,
  DELETE_MODEL: (id: string) => `/models/${id}`,
  GENERATE_MODEL_KEY: (id: string) => `/models/${id}/keys`,
  GET_MODEL_RESOURCES: (id: string) => `/models/${id}/resources`,
};
