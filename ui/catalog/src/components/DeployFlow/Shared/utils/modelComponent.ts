import { MODEL_COMPONENT_CATEGORY } from "@/constants/app.constants";
import type {
  CatalogModel,
  DeployOptionsLink,
  DeploymentComponent,
  ModelOption,
  ModelDeployment,
} from "@/types/api.types";
import type {
  ComponentConfig,
  ModelComponentSource,
} from "@/components/DeployFlow/Shared/types";

/** The minimum of a deploy-options component and provider the model helpers need. */
interface ModelComponentLike {
  category?: string;
}

interface ModelProviderLike {
  models?: DeployOptionsLink;
  instances?: DeployOptionsLink;
  schema?: string;
}

/**
 * True when the provider is served by Model Management. Both checks are needed:
 * `category` is reported per component but copied from its first categorised provider,
 * while `models`/`instances` are only set on providers that are themselves model
 * providers (for example, a user-uploaded provider of the same type has neither).
 * Anything else keeps the existing schema-based flow.
 */
export function isModelProvider(
  component: ModelComponentLike | undefined,
  provider: ModelProviderLike | undefined,
): boolean {
  return (
    component?.category === MODEL_COMPONENT_CATEGORY && !!provider?.models?.url
  );
}

/**
 * Catalog models the provider can serve. `GET /catalog/models` is not filtered by
 * provider (providers of the same deployment type share the response), so the
 * filter happens here.
 */
export function filterModelsForProvider(
  models: CatalogModel[],
  providerId: string,
): CatalogModel[] {
  return models.filter((m) => m.providers?.some((p) => p.id === providerId));
}

/**
 * Dropdown options for the models a provider serves, taken directly from the
 * catalog response. `isDefault` is the provider's own `default_model` flag.
 */
export function toModelOptions(
  models: CatalogModel[],
  provider: { id: string; name: string },
): ModelOption[] {
  return filterModelsForProvider(models, provider.id).map((m) => ({
    id: m.id,
    text: m.id,
    description: m.description,
    providerId: provider.id,
    providerName: provider.name,
    isDefault:
      m.providers?.find((p) => p.id === provider.id)?.default_model === true,
  }));
}

/**
 * The model a provider deploys when none is chosen: the one it flags as default,
 * otherwise the first. This is the rule the backend applied when it built the
 * schema `default` for these providers.
 */
export function getDefaultModelId(
  options: ModelOption[] | undefined,
): string | undefined {
  if (!options?.length) return undefined;
  return (options.find((o) => o.isDefault) ?? options[0]).id;
}

/** True when the provider exposes a schema URL (credentials and similar params). */
export function hasProviderSchema(
  provider: ModelProviderLike | undefined,
): boolean {
  return !!provider?.schema;
}

/** Optional Backend and Model filters of the instances table (each matches any value). */
export interface ModelInstanceFilters {
  providerIds?: string[];
  models?: string[];
}

/** True when the user picked an already-deployed instance instead of a new model. */
export function usesExistingInstance(
  config: ComponentConfig | undefined,
): boolean {
  return config?.mode === "existing";
}

/** True when the user picked an already-deployed instance whose deployment type is remote. */
export function isRemoteInstance(config: ComponentConfig | undefined): boolean {
  return (
    usesExistingInstance(config) &&
    config?.instance?.deployment_type === "remote"
  );
}

/**
 * Builds the deployment entry of a model component. The backend accepts two shapes:
 * an existing instance is `{component_type, instance_id}` alone (any other field is
 * rejected), a new deployment is `{component_type, provider_id, version, model, params}`
 * with `model` at the top level and not inside `params`.
 */
export function buildModelDeploymentComponent(
  componentType: string,
  config: ComponentConfig,
  providerId: string,
  version: string,
  params: Record<string, unknown>,
): DeploymentComponent {
  if (usesExistingInstance(config)) {
    return { component_type: componentType, instance_id: config.instanceId };
  }

  const { model: modelParam, ...rest } = params;
  const component: DeploymentComponent = {
    component_type: componentType,
    provider_id: providerId,
    version,
  };
  if (typeof modelParam === "string" && modelParam !== "") {
    component.model = modelParam;
  }
  if (Object.keys(rest).length > 0) {
    component.params = rest;
  }
  return component;
}

/**
 * `instances.url` for the provider selected on a component, or undefined when that
 * provider is not served by Model Management (so no toggle is offered).
 */
export function getInstancesUrl(
  component: ModelComponentSource | undefined,
  providerId: string | undefined,
): string | undefined {
  if (!component || !providerId) return undefined;
  const provider = component.providers.find((p) => p.id === providerId);
  return isModelProvider(component, provider)
    ? provider?.instances?.url
    : undefined;
}

/** Config for an existing instance picked in the table, or one with the pick cleared. */
export function withInstanceSelection(
  config: ComponentConfig,
  instance: ModelDeployment | null,
): ComponentConfig {
  if (!instance) {
    return {
      ...config,
      mode: "existing",
      instanceId: undefined,
      instance: undefined,
    };
  }
  return {
    ...config,
    mode: "existing",
    instanceId: instance.id,
    instance: {
      name: instance.name,
      model: instance.model,
      backend: instance.provider?.name ?? "",
      deployment_type: instance.deployment_type,
    },
  };
}

/** Config after the toggle moved to `mode`; leaving "existing" drops the pick. */
export function withModelMode(
  config: ComponentConfig,
  mode: "new" | "existing",
): ComponentConfig {
  return {
    ...config,
    mode,
    instanceId: undefined,
    instance: undefined,
  };
}

/** True when a component uses an existing instance but none is chosen yet. */
export function hasMissingInstance(
  components: Record<string, ComponentConfig> | undefined,
): boolean {
  return Object.values(components ?? {}).some(
    (c) => usesExistingInstance(c) && !c.instanceId,
  );
}
