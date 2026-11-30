import { useMemo, useEffect, useCallback } from "react";
import { formatVersion } from "@/utils/string";
import { InlineNotification } from "@carbon/react";
import styles from "../../Shared/DeployFlow.shared.module.scss";
import type { StepProps } from "../types";
import type { ServiceConfig, ServiceConfigField } from "../../Shared/types";
import type { ComponentConfig, DeployFormData } from "../../Shared/types";
import { ResourceRequirementsPanel } from "../../Shared/components/ResourceRequirementsPanel";
import { DAKnowledgeBase } from "./DAKnowledgeBase";
import {
  SharedStepTwo,
  type SharedStepTwoServiceItem,
} from "../../Shared/steps/SharedStepTwo";
import { useResources } from "../../Shared/hooks/useResources";
import { getResourceSharingKey } from "../utils/resourceSharing";
import {
  sumProviderResources,
  type ProviderResourceEntry,
} from "../../Shared/utils/resources";
import {
  addEntryResources,
  getModelProfileRequests,
  type GetModelProfiles,
  type ResourceEntry,
} from "../../Shared/utils/modelResources";
import { useModelProfiles } from "../../Shared/hooks/useModelProfiles";
import { ModelProfilesErrorToast } from "../../Shared/components/ModelProfilesErrorToast";
import { useDeployStore, type ServiceParamsCache } from "@/store/deploy.store";
import { parseSchema, getFieldDefault } from "@/utils/schemaParser";
import type {
  DeployOptionsResponse,
  DeployOptionsComponent as Component,
  ModelOption,
  Provider,
} from "@/types/api.types";
import { COMPONENT_TYPES, DEFAULT_RUNTIME } from "@/constants";
import { isKnowledgeBaseComponent } from "../utils/knowledgeBase";
import {
  getDefaultModelId,
  usesExistingInstance,
} from "../../Shared/utils/modelComponent";

type InferenceOptions = {
  options: Array<{ id: string; text: string }>;
  modelsWithProviders: ModelOption[];
};

function buildInferenceOptions(
  providerModelsByType: Record<string, Record<string, ModelOption[]>>,
  componentType: string,
): InferenceOptions {
  const providerModels = providerModelsByType[componentType] || {};
  const seen = new Set<string>();
  const options: Array<{ id: string; text: string }> = [];
  const modelsWithProviders: ModelOption[] = [];

  // Model Management providers: models come straight from `models.url`.
  Object.values(providerModels).forEach((models) => {
    models.forEach((model) => {
      modelsWithProviders.push(model);
      if (!seen.has(model.id)) {
        seen.add(model.id);
        options.push({ id: model.id, text: model.text });
      }
    });
  });

  return { options, modelsWithProviders };
}

// StepProps narrowed so services carry the base ServiceConfig.
// Worker props are only needed on step one (SharedStepOne), not here.
type DAStepProps = Omit<
  StepProps,
  "formData" | "workers" | "isLoadingWorkers" | "refetchWorkers"
> & {
  formData: Omit<DeployFormData, "services"> & {
    services: Record<string, ServiceConfig>;
  };
  runtime?: string;
  /** Set once the user tried to continue without picking an existing instance. */
  showKnowledgeBaseInstanceError?: boolean;
};

type DAFormData = DAStepProps["formData"];

// The selected components of the deployment, as the resource calculation reads them.
const collectDAResourceEntries = (
  formData: DAFormData,
  deployOptions: DeployOptionsResponse,
): ResourceEntry[] => {
  const entries: ResourceEntry[] = [];

  // Global components — shared across all services
  deployOptions.global_components.forEach((globalComponent) => {
    const globalConfig = formData.globalComponents[globalComponent.type];
    if (!globalConfig?.providerId) return;

    // Global components carry no resources or recommendations of their own; both are
    // read from the provider of the first service that offers it.
    let resourceProvider: Provider | undefined;
    let resourceComponent: Component | undefined;
    for (const service of deployOptions.services) {
      const serviceComponent = service.components.find(
        (c) => c.type === globalComponent.type,
      );
      if (serviceComponent) {
        resourceProvider = serviceComponent.providers.find(
          (p) => p.id === globalConfig.providerId,
        );
        resourceComponent = serviceComponent;
        if (resourceProvider?.resources) break;
      }
    }

    if (!resourceProvider || !resourceComponent) return;

    entries.push({
      componentType: globalComponent.type,
      category: resourceComponent.category ?? globalComponent.category,
      provider: resourceProvider,
      config: globalConfig,
      fallbackKey: getResourceSharingKey(
        "global",
        globalComponent.type,
        globalConfig.providerId,
        globalConfig.params || {},
      ),
    });
  });

  // Service-specific components for each enabled service
  Object.entries(formData.services).forEach(([serviceId, serviceConfig]) => {
    if (!serviceConfig.enabled) return;

    const service = deployOptions.services.find((s) => s.id === serviceId);
    if (!service) return;

    service.components.forEach((component) => {
      const isGlobalComponent = deployOptions.global_components.some(
        (gc) => gc.type === component.type,
      );
      if (isGlobalComponent) return;

      const componentConfig = serviceConfig.components[component.type];
      if (!componentConfig) return;

      const selectedProviderId = componentConfig.providerId;
      if (!selectedProviderId) return;

      const provider = component.providers.find(
        (p) => p.id === selectedProviderId,
      );
      if (!provider) return;

      entries.push({
        componentType: component.type,
        category: component.category,
        provider,
        config: componentConfig,
        fallbackKey: getResourceSharingKey(
          serviceId,
          component.type,
          selectedProviderId,
          componentConfig.params || {},
        ),
      });
    });
  });

  return entries;
};

const calculateDARequiredResources = (
  formData: DAFormData,
  deployOptions: DeployOptionsResponse,
  entries: ResourceEntry[],
  getProfiles: GetModelProfiles,
) => {
  const uniqueProviders: Record<string, ProviderResourceEntry> = {};

  Object.entries(formData.services).forEach(([serviceId, serviceConfig]) => {
    if (!serviceConfig.enabled) return;

    const service = deployOptions.services.find((s) => s.id === serviceId);
    if (!service?.resources) return;

    const serviceKey = `service-${serviceId}`;
    if (!uniqueProviders[serviceKey]) {
      uniqueProviders[serviceKey] = {
        cpu: service.resources.cpu || 0,
        memory: service.resources.memory || 0,
        storage: service.resources.storage || 0,
        accelerators: { ...(service.resources.accelerators || {}) },
      };
    }
  });

  addEntryResources(uniqueProviders, entries, getProfiles);

  return sumProviderResources(uniqueProviders);
};

export const DAStepTwo: React.FC<DAStepProps> = ({
  title,
  formData,
  onChange,
  deployOptions,
  providerParamsByType,
  providerModelsByType,
  onEditingChange,
  onResourceStatusChange,
  onComponentError,
  runtime = DEFAULT_RUNTIME,
  showKnowledgeBaseInstanceError = false,
}) => {
  const { getServiceDescription } = useDeployStore();
  const serviceParamsError = useDeployStore(
    (state) => state.serviceParamsError,
  );
  const providerParamsError = useDeployStore(
    (state) => state.providerParamsError,
  );
  const serviceParamsMap = useDeployStore((state) => state.serviceParams);

  const failedServiceNames = useMemo(() => {
    return deployOptions.services
      .filter((s) => !!serviceParamsError[`${runtime}:${s.id}`])
      .map((s) => s.name || s.id);
  }, [deployOptions.services, serviceParamsError, runtime]);

  // Check if any service-component provider schema failed to load (background pairs).
  const hasProviderParamsError = useMemo(() => {
    return deployOptions.services.some((s) =>
      s.components.some((c) =>
        c.providers.some(
          (p) => !!providerParamsError[`${runtime}:${c.type}:${p.id}`],
        ),
      ),
    );
  }, [deployOptions.services, providerParamsError, runtime]);

  // Knowledge base (global component) schema failures. Uses the selected
  // provider, falling back to the default so cold-open failures are surfaced.
  const failedGlobalComponentNames = useMemo(() => {
    return deployOptions.global_components
      .filter((component) => {
        const selectedProviderId =
          formData.globalComponents[component.type]?.providerId ||
          component.providers.find((p) => p.default)?.id ||
          component.providers[0]?.id;
        if (!selectedProviderId) return false;
        return !!providerParamsError[
          `${runtime}:${component.type}:${selectedProviderId}`
        ];
      })
      .map((c) => c.name);
  }, [
    deployOptions.global_components,
    formData.globalComponents,
    providerParamsError,
    runtime,
  ]);

  useEffect(() => {
    onComponentError?.(
      failedServiceNames.length > 0 ||
        hasProviderParamsError ||
        failedGlobalComponentNames.length > 0,
    );
  }, [
    failedServiceNames,
    hasProviderParamsError,
    failedGlobalComponentNames,
    onComponentError,
  ]);

  const { resources, resourcesLoading, resourcesError } = useResources(
    formData.workerName,
  );
  const resourceEntries = useMemo(
    () => collectDAResourceEntries(formData, deployOptions),
    [formData, deployOptions],
  );
  const { getProfiles, profilesLoading, profilesError } = useModelProfiles(
    getModelProfileRequests(resourceEntries),
    runtime,
  );
  const calculatedResources = useMemo(
    () =>
      calculateDARequiredResources(
        formData,
        deployOptions,
        resourceEntries,
        getProfiles,
      ),
    [formData, deployOptions, resourceEntries, getProfiles],
  );

  const serviceVersionOptions = useMemo(
    () => [
      { id: deployOptions.version, text: formatVersion(deployOptions.version) },
    ],
    [deployOptions.version],
  );

  // Idempotently seed service-level params from schema defaults when schemas
  // arrive asynchronously after form initialization. Only seeds fields that are
  // not yet set — preserves any user edits already made.
  const seedNoComponentServiceParams = useCallback(() => {
    const serviceUpdates: Record<string, ServiceConfig> = {};

    deployOptions.services.forEach((service) => {
      const schemaCacheEntry = serviceParamsMap[`${runtime}:${service.id}`] as
        ServiceParamsCache | undefined;
      if (!schemaCacheEntry?.data) return;

      const serviceConfig = formData.services[service.id];
      if (!serviceConfig) return;

      const fields = parseSchema(schemaCacheEntry.data);
      const updates: Record<string, unknown> = {};

      fields.forEach((field) => {
        if (field.uiOnly) return;
        // Only seed fields not yet set — preserves user edits
        if (serviceConfig.params?.[field.key] !== undefined) return;
        updates[field.key] = getFieldDefault(field);
      });

      if (Object.keys(updates).length > 0) {
        serviceUpdates[service.id] = {
          ...serviceConfig,
          params: { ...serviceConfig.params, ...updates },
        };
      }
    });

    if (Object.keys(serviceUpdates).length > 0) {
      onChange({
        services: { ...formData.services, ...serviceUpdates },
      });
    }
  }, [
    deployOptions.services,
    formData.services,
    serviceParamsMap,
    onChange,
    runtime,
  ]);

  useEffect(() => {
    seedNoComponentServiceParams();
  }, [seedNoComponentServiceParams]);

  // Populate default model params once provider models are loaded.
  // Guarded by `if (config.params?.model) return` so this is idempotent —
  // safe to re-run whenever services or models change.
  useEffect(() => {
    if (Object.keys(providerModelsByType).length === 0) return;

    const serviceUpdates: Record<string, ServiceConfig> = {};
    let hasUpdates = false;

    Object.entries(formData.services).forEach(([serviceId, serviceConfig]) => {
      const componentUpdates: Record<string, ComponentConfig> = {};
      let hasComponentUpdates = false;

      Object.entries(serviceConfig.components).forEach(
        ([componentType, config]) => {
          if (config.params?.model || usesExistingInstance(config)) return;

          const providerModels =
            providerModelsByType[componentType]?.[config.providerId];
          const defaultModel = providerModels
            ? getDefaultModelId(providerModels)
            : undefined;

          if (defaultModel) {
            componentUpdates[componentType] = {
              ...config,
              params: { ...config.params, model: defaultModel },
            };
            hasComponentUpdates = true;
          }
        },
      );

      if (hasComponentUpdates) {
        serviceUpdates[serviceId] = {
          ...serviceConfig,
          components: { ...serviceConfig.components, ...componentUpdates },
        };
        hasUpdates = true;
      }
    });

    if (hasUpdates) {
      onChange({ services: { ...formData.services, ...serviceUpdates } });
    }
  }, [providerModelsByType, formData.services, onChange]);

  const {
    options: deduplicatedLlmOptions,
    modelsWithProviders: daLlmModelsWithProviders,
  } = useMemo(
    () => buildInferenceOptions(providerModelsByType, COMPONENT_TYPES.LLM),
    [providerModelsByType],
  );

  const {
    options: deduplicatedRerankerOptions,
    modelsWithProviders: daRerankerModelsWithProviders,
  } = useMemo(
    () => buildInferenceOptions(providerModelsByType, COMPONENT_TYPES.RERANKER),
    [providerModelsByType],
  );

  // Build the services array for SharedStepTwo
  const serviceItems = useMemo((): SharedStepTwoServiceItem[] => {
    return deployOptions.services
      .flatMap((service) => {
        const serviceConfig = formData.services[service.id];
        if (!serviceConfig) return [];

        const fields: ServiceConfigField[] = [
          {
            key: "version" as keyof ServiceConfig,
            label: "Service version",
            options: serviceVersionOptions,
          },
        ];

        let llmComponent: Component | null = null;
        let rerankerComponent: Component | null = null;

        service.components.forEach((component) => {
          const isKbComponent = isKnowledgeBaseComponent(
            component.type,
            deployOptions,
          );

          if (
            !llmComponent &&
            component.type === COMPONENT_TYPES.LLM &&
            !isKbComponent
          ) {
            llmComponent = component as Component;
          }
          if (
            !rerankerComponent &&
            component.type === COMPONENT_TYPES.RERANKER &&
            !isKbComponent
          ) {
            rerankerComponent = component as Component;
          }

          // Knowledge base components (embedding, vector store) are already shown in
          // DAKnowledgeBase at the top of the step — skip them here so they
          // don't appear again in each service card.
          if (isKbComponent) return;

          if (
            component.type === COMPONENT_TYPES.LLM &&
            deduplicatedLlmOptions.length > 0
          ) {
            fields.push({
              key: component.type as keyof ServiceConfig,
              label: component.name,
              options: deduplicatedLlmOptions,
              isModelFirst: true,
              deployComponent: component,
            });
            return;
          }
          if (
            component.type === COMPONENT_TYPES.RERANKER &&
            deduplicatedRerankerOptions.length > 0
          ) {
            fields.push({
              key: component.type as keyof ServiceConfig,
              label: component.name,
              options: deduplicatedRerankerOptions,
              isModelFirst: true,
              deployComponent: component,
            });
            return;
          }

          const providersByDisplayName = new Map<
            string,
            (typeof component.providers)[0]
          >();
          component.providers.forEach((provider) => {
            const modelTitle =
              providerModelsByType[component.type]?.[provider.id]?.[0]?.text;
            const displayName = modelTitle || provider.name;
            const existing = providersByDisplayName.get(displayName);
            if (!existing || (provider.default && !existing.default)) {
              providersByDisplayName.set(displayName, provider);
            }
          });

          const providers: Array<{ id: string; text: string }> = [];
          providersByDisplayName.forEach((provider, displayName) => {
            providers.push({ id: provider.id, text: displayName });
          });

          fields.push({
            key: component.type as keyof ServiceConfig,
            label: component.name,
            options: providers,
            deployComponent: component,
          });
        });

        const serviceSchema =
          (
            serviceParamsMap[`${runtime}:${service.id}`] as
              ServiceParamsCache | undefined
          )?.data ?? null;

        return [
          {
            serviceId: service.id,
            serviceName: service.name,
            description: getServiceDescription(service.id),
            config: serviceConfig,
            fields,
            inferenceComponent: llmComponent ?? rerankerComponent,
            serviceSchema,
            llmModelsWithProviders: llmComponent
              ? daLlmModelsWithProviders
              : daRerankerModelsWithProviders,
          },
        ];
      })
      .sort((a, b) => a.serviceName.localeCompare(b.serviceName));
  }, [
    deployOptions,
    formData.services,
    serviceVersionOptions,
    providerModelsByType,
    serviceParamsMap,
    daLlmModelsWithProviders,
    daRerankerModelsWithProviders,
    deduplicatedLlmOptions,
    deduplicatedRerankerOptions,
    getServiceDescription,
    runtime,
  ]);

  const handleServiceChange = (serviceId: string, updated: ServiceConfig) => {
    onChange({ services: { ...formData.services, [serviceId]: updated } });
  };

  return (
    <>
      <div className={styles.stepHeader}>
        <h2 className={styles.stepTitle}>{title}</h2>
      </div>

      {profilesError && <ModelProfilesErrorToast />}

      <ResourceRequirementsPanel
        calculatedResources={calculatedResources}
        resourceData={resources}
        resourcesLoading={resourcesLoading || profilesLoading}
        resourcesError={resourcesError}
        onResourceStatusChange={onResourceStatusChange}
      />

      {failedGlobalComponentNames.length > 0 && (
        <InlineNotification
          kind="error"
          title={`Failed to load configurations of ${failedGlobalComponentNames.join(", ")}.`}
          subtitle="Cancel and reopen to try again."
          lowContrast
          hideCloseButton
        />
      )}

      {(failedServiceNames.length > 0 || hasProviderParamsError) && (
        <InlineNotification
          kind="error"
          title={
            failedServiceNames.length > 0
              ? `Failed to load configuration for ${failedServiceNames.join(", ")}.`
              : "Failed to load service configuration options."
          }
          subtitle="Cancel and reopen to try again."
          lowContrast
          hideCloseButton
        />
      )}

      <div className={styles.formSection}>
        <DAKnowledgeBase
          formData={formData}
          onChange={onChange}
          deployOptions={deployOptions}
          providerModelsByType={providerModelsByType}
          runtime={runtime}
          showInstanceError={showKnowledgeBaseInstanceError}
        />
        <SharedStepTwo
          services={serviceItems}
          providerParamsByType={providerParamsByType}
          onChange={handleServiceChange}
          onEditingChange={onEditingChange}
        />
      </div>
    </>
  );
};
