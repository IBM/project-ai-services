import type {
  DeployFormData,
  ComponentConfig,
} from "@/components/DeployFlow/Shared/types";
import type {
  ServiceDeployOptions,
  ProviderSchema,
  JSONSchema,
  ServiceDeploymentPayload,
  DeploymentComponent,
  DeploymentService,
  ConnectorRef,
} from "@/types/api.types";
import { fetchProviderSchema } from "@/api/applications.api";
import { splitServiceParams } from "@/components/DeployFlow/Shared/utils/paramFilter";
import {
  buildModelDeploymentComponent,
  hasProviderSchema,
  isModelProvider,
  isRemoteInstance,
  usesExistingInstance,
} from "@/components/DeployFlow/Shared/utils/modelComponent";

// Connectors are attached when the service accepts them, a source is selected, and the
// user enabled upload-from-source (or the service makes its data connector mandatory)
function shouldAttachConnectors(
  formData: DeployFormData,
  deployOptions: ServiceDeployOptions,
): boolean {
  return (
    !!deployOptions.accepts_datasource &&
    (!!formData.uploadFromSourceEnabled ||
      deployOptions.datasource?.required === true) &&
    (formData.dataSources?.length ?? 0) > 0
  );
}

/**
 * Re-nests a flat params object to match the structure of the given JSON Schema.
 */
function nestParamsBySchema(
  flatParams: Record<string, unknown>,
  schema: { properties?: Record<string, unknown> } | null | undefined,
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
 * Extracts parameters with their defaults from a provider schema
 * Uses cached schema if provided, otherwise fetches it
 */
async function getProviderSchemaParams(
  componentType: string,
  providerId: string,
  cachedSchema?: ProviderSchema | null,
): Promise<Record<string, unknown>> {
  try {
    // Use cached schema if available
    const schema =
      cachedSchema || (await fetchProviderSchema(componentType, providerId));
    const params: Record<string, unknown> = {};

    // Extract all properties with default values from schema
    if (schema?.properties) {
      for (const [key, property] of Object.entries(schema.properties)) {
        if (property && property.default !== undefined) {
          params[key] = property.default;
        }
      }
    }

    return params;
  } catch {
    // If schema fetch fails (e.g., 404 for components without params like vector_store),
    // return empty params object - this is expected behavior
    console.debug(
      `No schema found for ${componentType}/${providerId} - this is normal for components without parameters`,
    );
    return {};
  }
}

/**
 * Gets the provider version from the API response
 */
function getProviderVersion(
  componentType: string,
  providerId: string,
  deployOptions: ServiceDeployOptions,
): string {
  // Find in service components
  const component = deployOptions.components.find(
    (c) => c.type === componentType,
  );
  const provider = component?.providers.find((p) => p.id === providerId);
  if (provider?.version) {
    return provider.version;
  }

  // Version must come from API - throw error if not found
  throw new Error(
    `Provider version not found in API response for component type "${componentType}" and provider "${providerId}". ` +
      `This indicates a configuration issue - all provider versions must be defined in the API response.`,
  );
}

// Builds a deployment component from ComponentConfig
async function buildDeploymentComponent(
  componentType: string,
  componentConfig: ComponentConfig,
  deployOptions: ServiceDeployOptions,
  schemaPromise: Promise<Record<string, unknown>>,
): Promise<DeploymentComponent> {
  const schemaParams = await schemaPromise;

  // Start from schema defaults, then apply user values (model and credentials).
  // Only non-empty user values are written so empty strings don't override a valid default.
  const params = { ...schemaParams };
  for (const [key, value] of Object.entries(componentConfig.params ?? {})) {
    if (value !== undefined && value !== null && value !== "") {
      params[key] = value;
    }
  }

  // Model Management components use their own request shapes (a new model, or an
  // existing instance). Every other component keeps the shape below.
  const componentDef = deployOptions.components.find(
    (c) => c.type === componentType,
  );
  const providerDef = componentDef?.providers.find(
    (p) => p.id === componentConfig.providerId,
  );
  if (isModelProvider(componentDef, providerDef)) {
    return buildModelDeploymentComponent(
      componentType,
      componentConfig,
      componentConfig.providerId,
      usesExistingInstance(componentConfig)
        ? ""
        : getProviderVersion(
            componentType,
            componentConfig.providerId,
            deployOptions,
          ),
      params,
    );
  }

  // Build base component
  const component: DeploymentComponent = {
    component_type: componentType,
    provider_id: componentConfig.providerId,
    version: getProviderVersion(
      componentType,
      componentConfig.providerId,
      deployOptions,
    ),
  };

  // Only include params if there are actual parameters
  // This prevents sending empty params objects for components like vector_store
  if (Object.keys(params).length > 0) {
    component.params = params;
  }

  return component;
}

export async function transformToDeploymentPayload(
  formData: DeployFormData,
  deployOptions: ServiceDeployOptions,
  cachedSchemas?: Record<string, ProviderSchema>,
  serviceSchema?: JSONSchema | null,
): Promise<ServiceDeploymentPayload> {
  const services: DeploymentService[] = [];

  // Collect all unique provider/component combinations to fetch in parallel
  const schemaFetchPromises = new Map<
    string,
    Promise<Record<string, unknown>>
  >();

  const getSchemaPromise = (
    componentType: string,
    providerId: string,
    currentServiceId: string,
    skip = false,
  ) => {
    // An existing instance needs no schema defaults, so don't fetch a schema for it.
    if (skip) return Promise.resolve({});
    // A Model Management provider takes its models from `models.url`; the schema is
    // only for other params and exists only when the provider exposes a schema URL.
    const componentDef = deployOptions.components.find(
      (c) => c.type === componentType,
    );
    const providerDef = componentDef?.providers.find(
      (p) => p.id === providerId,
    );
    if (
      isModelProvider(componentDef, providerDef) &&
      !hasProviderSchema(providerDef)
    ) {
      return Promise.resolve({});
    }
    const key = `${componentType}:${providerId}`;
    if (!schemaFetchPromises.has(key)) {
      // cachedSchemas keys are pre-resolved to "serviceId:componentType:providerId" by the caller
      const cacheKey = `${currentServiceId}:${componentType}:${providerId}`;
      const cachedSchema = cachedSchemas?.[cacheKey] || null;

      schemaFetchPromises.set(
        key,
        getProviderSchemaParams(componentType, providerId, cachedSchema),
      );
    }
    return schemaFetchPromises.get(key)!;
  };

  for (const [currentServiceId, serviceConfig] of Object.entries(
    formData.services,
  )) {
    if (!serviceConfig.enabled) continue;

    const hasComponents = Object.keys(serviceConfig.components).length > 0;

    // ── Scenario B / D: no provider components ──────────────────────────────
    // Emit components:[] and attach params only when something was collected.
    if (!hasComponents) {
      const entry: DeploymentService = {
        catalog_id: currentServiceId,
        version: serviceConfig.version,
        components: [],
      };
      if (
        serviceConfig.params &&
        Object.keys(serviceConfig.params).length > 0
      ) {
        entry.params = nestParamsBySchema(
          serviceConfig.params as Record<string, unknown>,
          serviceSchema,
        );
      }
      // Attach datasource connectors if applicable
      if (shouldAttachConnectors(formData, deployOptions)) {
        entry.connectors = (formData.dataSources ?? []).map(
          (id): ConnectorRef => ({
            id,
            type: "datasource",
          }),
        );
      }
      services.push(entry);
      continue; // skip provider-component logic entirely
    }

    // ── Scenario A / C: has provider components ──────────────────────────────
    // Every component keeps its credentials in componentConfig.params, so the
    // service-level params hold only service-schema values.
    const { serviceBackendParams } = splitServiceParams(
      serviceConfig.params || {},
      serviceSchema ?? null,
    );

    const componentPromises: Promise<DeploymentComponent>[] = [];
    const modelConnectors: ConnectorRef[] = [];

    for (const [componentType, componentConfig] of Object.entries(
      serviceConfig.components,
    )) {
      if (isRemoteInstance(componentConfig)) {
        if (componentConfig.instanceId) {
          modelConnectors.push({
            type: "models",
            id: componentConfig.instanceId,
          });
        }
        continue;
      }

      componentPromises.push(
        buildDeploymentComponent(
          componentType,
          componentConfig,
          deployOptions,
          getSchemaPromise(
            componentType,
            componentConfig.providerId,
            currentServiceId,
            usesExistingInstance(componentConfig),
          ),
        ),
      );
    }

    // Wait for all components of this service to be ready
    const components = await Promise.all(componentPromises);

    const deploymentService: DeploymentService = {
      catalog_id: currentServiceId,
      version: serviceConfig.version,
      components,
    };

    // Scenario C: attach service-level schema params at the service level
    if (Object.keys(serviceBackendParams).length > 0) {
      deploymentService.params = nestParamsBySchema(
        serviceBackendParams,
        serviceSchema,
      );
    }

    // Attach connectors: remote models and/or datasource connectors
    const connectors: ConnectorRef[] = [...modelConnectors];

    if (shouldAttachConnectors(formData, deployOptions)) {
      connectors.push(
        ...(formData.dataSources ?? []).map((id): ConnectorRef => ({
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
    deployment_type: "service",
    services,
    worker_name: formData.workerName,
  };
}
