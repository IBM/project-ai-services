import type {
  DeployFormData,
  ComponentConfig,
} from "@/components/DeployFlow/Shared/types";
import type {
  DeployOptionsResponse,
  DeployOptionsService as Service,
  DeployOptionsComponent as Component,
  Provider,
  ArchitectureDeploymentPayload,
  ConnectorRef,
  DeploymentComponent,
  DeploymentService,
  ProviderSchema,
} from "@/types/api.types";
import { COMPONENT_TYPES } from "@/constants";
import { splitServiceParams } from "@/components/DeployFlow/Shared/utils/paramFilter";
import {
  buildModelDeploymentComponent,
  isModelProvider,
  isRemoteInstance,
  usesExistingInstance,
} from "@/components/DeployFlow/Shared/utils/modelComponent";
import { isKnowledgeBaseComponent } from "./knowledgeBase";

/**
 * Re-nests a flat params object to match the structure of the given JSON Schema.
 */
function nestParamsBySchema(
  flatParams: Record<string, unknown>,
  schema: ProviderSchema | null | undefined,
): Record<string, unknown> {
  if (!schema?.properties || Object.keys(flatParams).length === 0) {
    return flatParams;
  }

  const result: Record<string, unknown> = {};

  for (const [key, value] of Object.entries(flatParams)) {
    let placed = false;
    for (const [wrapperKey, wrapperProp] of Object.entries(schema.properties)) {
      const prop = wrapperProp as
        | {
            type?: string;
            properties?: Record<string, unknown>;
          }
        | undefined;
      if (
        prop?.type === "object" &&
        prop.properties &&
        key in prop.properties
      ) {
        if (!result[wrapperKey]) {
          result[wrapperKey] = {};
        }
        (result[wrapperKey] as Record<string, unknown>)[key] = value;
        placed = true;
        break;
      }
    }
    if (!placed) {
      // Top-level key in schema (or not in schema) — keep flat
      result[key] = value;
    }
  }

  return result;
}

/**
 * Gets the provider version from the API response
 * Searches service-specific components first, then falls back to global components
 * Throws error if version not found - version must come from API
 */
function getProviderVersion(
  componentType: string,
  providerId: string,
  serviceDefinition: Service | undefined,
  deployOptions: DeployOptionsResponse,
): string {
  // First, try to find in service-specific components
  if (serviceDefinition) {
    const component = serviceDefinition.components.find(
      (c: Component) => c.type === componentType,
    );
    const provider = component?.providers.find(
      (p: Provider) => p.id === providerId,
    );
    if (provider?.version) {
      return provider.version;
    }
  }

  // Fall back to global components
  const globalComponent = deployOptions.global_components.find(
    (c: Component) => c.type === componentType,
  );
  const globalProvider = globalComponent?.providers.find(
    (p: Provider) => p.id === providerId,
  );
  if (globalProvider?.version) {
    return globalProvider.version;
  }

  // Version must come from API - throw error if not found
  throw new Error(
    `Provider version not found in API response for component type "${componentType}" and provider "${providerId}". ` +
      `This indicates a configuration issue - all provider versions must be defined in the API response.`,
  );
}

/**
 * Builds a deployment component. extraParams carries inference credential params
 * that are merged on top of the component's own params.
 */
function buildDeploymentComponent(
  componentType: string,
  componentConfig: ComponentConfig,
  serviceDefinition: Service | undefined,
  deployOptions: DeployOptionsResponse,
  globalComponents: Record<string, ComponentConfig>,
  extraParams?: Record<string, unknown>,
): DeploymentComponent {
  // For global components (embedding, vector store), the user's selection lives
  // in globalComponents — use that as the authoritative source for both
  // providerId and params so changes made in DAKnowledgeBase are reflected in
  // the payload. The service-level componentConfig is only a fallback.
  const isKbComponent = isKnowledgeBaseComponent(componentType, deployOptions);
  const globalConfig = isKbComponent
    ? globalComponents[componentType]
    : undefined;

  const providerId = globalConfig?.providerId || componentConfig.providerId;

  // globalConfig (user's explicit selection) must win over the service-level
  // componentConfig which may carry a stale default-seeded model value.
  // extraParams (inference credentials) always take highest priority.
  let params: Record<string, unknown>;
  if (globalConfig) {
    params = {
      ...componentConfig.params,
      ...globalConfig.params,
      ...(extraParams || {}),
    };
  } else {
    params = { ...componentConfig.params, ...(extraParams || {}) };
  }

  // Model Management components use their own request shapes (a new model, or an
  // existing instance). The user's selection follows the same precedence as above:
  // the global (knowledge base) config wins over the service-level one.
  const componentDef = serviceDefinition?.components.find(
    (c: Component) => c.type === componentType,
  );
  const globalComponentDef = deployOptions.global_components.find(
    (c: Component) => c.type === componentType,
  );
  const modelComponentDef = componentDef ?? globalComponentDef;
  const providerDef = modelComponentDef?.providers.find(
    (p: Provider) => p.id === providerId,
  );
  if (isModelProvider(modelComponentDef, providerDef)) {
    const effectiveConfig = globalConfig ?? componentConfig;
    return buildModelDeploymentComponent(
      componentType,
      effectiveConfig,
      providerId,
      usesExistingInstance(effectiveConfig)
        ? ""
        : getProviderVersion(
            componentType,
            providerId,
            serviceDefinition,
            deployOptions,
          ),
      params,
    );
  }

  const component: DeploymentComponent = {
    component_type: componentType,
    provider_id: providerId,
    version: getProviderVersion(
      componentType,
      providerId,
      serviceDefinition,
      deployOptions,
    ),
  };

  if (Object.keys(params).length > 0) {
    component.params = params;
  }

  return component;
}

export function transformToDeploymentPayload(
  formData: DeployFormData,
  deployOptions: DeployOptionsResponse,
  serviceSchemas: Record<string, ProviderSchema> = {},
  providerParamsByType: Record<string, Record<string, ProviderSchema>> = {},
): ArchitectureDeploymentPayload {
  const services: DeploymentService[] = [];

  for (const [serviceId, serviceConfig] of Object.entries(formData.services)) {
    if (!serviceConfig.enabled) {
      continue;
    }

    const serviceDefinition = deployOptions.services.find(
      (s) => s.id === serviceId,
    );
    if (!serviceDefinition) {
      continue;
    }

    // ── Scenario B / D: no provider components ──────────────────────────────
    if (serviceDefinition.components.length === 0) {
      const entry: DeploymentService = {
        catalog_id: serviceId,
        version: serviceConfig.version || formData.version,
        components: [],
      };
      if (
        serviceConfig.params &&
        Object.keys(serviceConfig.params).length > 0
      ) {
        entry.params = nestParamsBySchema(
          serviceConfig.params,
          serviceSchemas[serviceId] ?? null,
        );
      }
      if (
        serviceDefinition.accepts_datasource &&
        formData.uploadFromSourceEnabled &&
        formData.dataSources &&
        formData.dataSources.length > 0
      ) {
        entry.connectors = formData.dataSources.map((id): ConnectorRef => ({
          id,
          type: "datasource",
        }));
      }
      services.push(entry);
      continue;
    }

    // ── Scenario A / C: has provider components ──────────────────────────────
    // llm takes priority; fall back to reranker
    const inferenceComponentType =
      (
        serviceDefinition.components.find(
          (c) => c.type === COMPONENT_TYPES.LLM,
        ) ??
        serviceDefinition.components.find(
          (c) => c.type === COMPONENT_TYPES.RERANKER,
        )
      )?.type ?? null;

    const inferenceProviderId = inferenceComponentType
      ? serviceConfig.components[inferenceComponentType]?.providerId
      : null;
    const inferenceProviderSchema =
      inferenceComponentType && inferenceProviderId
        ? (providerParamsByType[inferenceComponentType]?.[
            inferenceProviderId
          ] ?? null)
        : null;

    const { serviceBackendParams, inferenceCredentialParams } =
      splitServiceParams(
        serviceConfig.params || {},
        serviceSchemas[serviceId] ?? null,
        inferenceProviderSchema,
      );

    const components: DeploymentComponent[] = [];
    const modelConnectors: ConnectorRef[] = [];

    for (const componentDef of serviceDefinition.components) {
      const componentConfig = serviceConfig.components[componentDef.type];

      if (componentConfig && componentConfig.providerId) {
        const isKb = isKnowledgeBaseComponent(componentDef.type, deployOptions);
        const effectiveConfig = isKb
          ? (formData.globalComponents[componentDef.type] ?? componentConfig)
          : componentConfig;

        if (isRemoteInstance(effectiveConfig)) {
          if (effectiveConfig.instanceId) {
            modelConnectors.push({
              type: "models",
              id: effectiveConfig.instanceId,
            });
          }
          continue;
        }

        const isInferenceComp = componentDef.type === inferenceComponentType;
        components.push(
          buildDeploymentComponent(
            componentDef.type,
            componentConfig,
            serviceDefinition,
            deployOptions,
            formData.globalComponents,
            isInferenceComp && Object.keys(inferenceCredentialParams).length > 0
              ? inferenceCredentialParams
              : undefined,
          ),
        );
      }
    }

    const deploymentService: DeploymentService = {
      catalog_id: serviceId,
      version: serviceConfig.version || formData.version,
      components,
    };

    if (Object.keys(serviceBackendParams).length > 0) {
      deploymentService.params = nestParamsBySchema(
        serviceBackendParams,
        serviceSchemas[serviceId] ?? null,
      );
    }

    // Attach connectors: remote models and/or datasource connectors
    const connectors: ConnectorRef[] = [...modelConnectors];

    if (
      serviceDefinition.accepts_datasource &&
      formData.uploadFromSourceEnabled &&
      formData.dataSources &&
      formData.dataSources.length > 0
    ) {
      connectors.push(
        ...formData.dataSources.map((id): ConnectorRef => ({
          id,
          type: "datasource",
        })),
      );
    }

    if (connectors.length > 0) {
      deploymentService.connectors = connectors;
    }

    services.push(deploymentService);
  }

  return {
    name: formData.name,
    catalog_id: deployOptions.id,
    version: formData.version,
    services,
    worker_name: formData.workerName,
  };
}
