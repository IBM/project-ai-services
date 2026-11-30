import { useMemo, useEffect } from "react";
import { formatVersion } from "@/utils/string";
import { InlineNotification, SkeletonText } from "@carbon/react";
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
import {
  getDefaultModelId,
  usesExistingInstance,
} from "../../Shared/utils/modelComponent";
import { DEFAULT_RUNTIME } from "@/constants";
import type { ServiceDeployOptions, ProviderSchema } from "@/types/api.types";
import { useResources } from "../../Shared/hooks/useResources";
import { useServiceDeployStore } from "@/store/serviceDeploy.store";
import styles from "../../Shared/DeployFlow.shared.module.scss";
import type { StepProps } from "../types";
import type {
  ServiceConfig,
  ServiceConfigField,
  DeployFormData,
} from "../../Shared/types";
import {
  ResourceRequirementsPanel,
  type CalculatedResources,
} from "../../Shared/components/ResourceRequirementsPanel";
import {
  SharedStepTwo,
  type SharedStepTwoServiceItem,
} from "../../Shared/steps/SharedStepTwo";

// The selected components of the enabled services, as the resource calculation reads them.
const collectResourceEntries = (
  formData: DeployFormData,
  deployOptions: ServiceDeployOptions,
): ResourceEntry[] => {
  const entries: ResourceEntry[] = [];

  Object.values(formData.services).forEach((serviceConfig) => {
    if (!serviceConfig.enabled) return;

    Object.entries(serviceConfig.components).forEach(
      ([componentType, componentConfig]) => {
        const selectedProviderId = componentConfig.providerId;
        if (!selectedProviderId) return;

        const component = deployOptions.components.find(
          (c) => c.type === componentType,
        );
        const provider = component?.providers.find(
          (p) => p.id === selectedProviderId,
        );
        if (!component || !provider) return;

        entries.push({
          componentType,
          category: component.category,
          provider,
          config: componentConfig,
          fallbackKey: `${selectedProviderId}-${componentType}`,
        });
      },
    );
  });

  return entries;
};

const calculateRequiredResources = (
  formData: DeployFormData,
  deployOptions: ServiceDeployOptions,
  entries: ResourceEntry[],
  getProfiles: GetModelProfiles,
): CalculatedResources => {
  const uniqueProviders: Record<string, ProviderResourceEntry> = {};

  Object.entries(formData.services).forEach(([serviceKey, serviceConfig]) => {
    if (!serviceConfig.enabled || !deployOptions.resources) return;

    const serviceResourceKey = `service-${serviceKey}`;
    if (!uniqueProviders[serviceResourceKey]) {
      uniqueProviders[serviceResourceKey] = {
        cpu: deployOptions.resources.cpu || 0,
        memory: deployOptions.resources.memory || 0,
        storage: deployOptions.resources.storage || 0,
        accelerators: { ...(deployOptions.resources.accelerators || {}) },
      };
    }
  });

  addEntryResources(uniqueProviders, entries, getProfiles);

  return sumProviderResources(uniqueProviders);
};

export const ServicesStepTwo: React.FC<StepProps> = ({
  title,
  formData,
  onChange,
  deployOptions,
  onEditingChange,
  onResourceStatusChange,
  selectedServiceId,
  serviceDescription,
  isLoadingOptions = false,
  onComponentError,
  runtime = DEFAULT_RUNTIME,
  serviceSchema = null,
}) => {
  const { resources, resourcesLoading, resourcesError } = useResources(
    formData.workerName,
  );

  const componentModels = useServiceDeployStore(
    (state) => state.componentModels,
  );
  const componentModelsError = useServiceDeployStore(
    (state) => state.componentModelsError,
  );
  const componentModelsLoading = useServiceDeployStore(
    (state) => state.componentModelsLoading,
  );
  const providerSchemas = useServiceDeployStore(
    (state) => state.providerSchemas,
  );

  // Ensure the loading skeleton covers initial deploy-options and service-schema
  const hasComponents = deployOptions.components.length > 0;

  // Every component (LLM, embedding, vector store, reranker, custom) can fail to
  // load its models independently — report all of them, not just one.
  const failedComponentNames = useMemo(() => {
    if (!selectedServiceId) return [];
    return deployOptions.components
      .filter(
        (c) =>
          !!componentModelsError[`${selectedServiceId}:${c.type}:${runtime}`],
      )
      .map((c) => c.name || c.type);
  }, [
    selectedServiceId,
    deployOptions.components,
    componentModelsError,
    runtime,
  ]);

  const hasComponentModelsError = failedComponentNames.length > 0;

  useEffect(() => {
    onComponentError?.(hasComponentModelsError);
  }, [hasComponentModelsError, onComponentError]);

  // Seed default model for every component type (LLM, embedding, vector store,
  // reranker, custom) when their models arrive from the store. Mirrors DA pattern:
  // prefer the default provider's first model, fall back to first overall.
  // Idempotent — skips when model is already set. Sets both providerId and params.model.
  useEffect(() => {
    if (!selectedServiceId) return;

    const serviceConfig = formData.services[selectedServiceId];
    if (!serviceConfig) return;

    if (deployOptions.components.length === 0) return;

    let hasUpdates = false;
    const updatedComponents = { ...serviceConfig.components };

    deployOptions.components.forEach((component) => {
      const componentConfig = serviceConfig.components[component.type];
      if (
        !componentConfig ||
        componentConfig.params?.model ||
        usesExistingInstance(componentConfig)
      )
        return;

      const models =
        componentModels[`${selectedServiceId}:${component.type}:${runtime}`] ??
        [];
      if (models.length === 0) return;

      // Prefer the default provider's default model, fall back to first overall.
      const defaultProviderId =
        componentConfig.providerId ||
        component.providers.find((p) => p.default)?.id ||
        component.providers[0]?.id;
      const providerModels = models.filter(
        (m) => m.providerId === defaultProviderId,
      );
      const candidates = providerModels.length > 0 ? providerModels : models;
      const defaultModelId = getDefaultModelId(candidates);
      const matchingModel = candidates.find((m) => m.id === defaultModelId);
      if (!matchingModel) return;

      updatedComponents[component.type] = {
        ...componentConfig,
        providerId: matchingModel.providerId,
        params: { ...componentConfig.params, model: matchingModel.id },
      };
      hasUpdates = true;
    });

    if (!hasUpdates) return;

    onChange({
      services: {
        ...formData.services,
        [selectedServiceId]: {
          ...serviceConfig,
          components: updatedComponents,
        },
      },
    });
  }, [
    selectedServiceId,
    formData.services,
    deployOptions.components,
    componentModels,
    onChange,
    runtime,
  ]);

  const selectedServiceConfig = selectedServiceId
    ? formData.services[selectedServiceId]
    : null;

  const resourceEntries = useMemo(
    () => collectResourceEntries(formData, deployOptions),
    [formData, deployOptions],
  );
  const { getProfiles, profilesLoading, profilesError } = useModelProfiles(
    getModelProfileRequests(resourceEntries),
    runtime,
  );
  const calculatedResources = useMemo(
    () =>
      calculateRequiredResources(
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

  // Build fields list for the single service card
  const serviceFields = useMemo((): ServiceConfigField[] => {
    if (!selectedServiceConfig) return [];

    const fields: ServiceConfigField[] = [
      {
        key: "version" as keyof ServiceConfig,
        label: "Service version",
        options: serviceVersionOptions,
      },
    ];

    deployOptions.components.forEach((component) => {
      const componentKey = `${selectedServiceId}:${component.type}:${runtime}`;
      // The store keeps one entry per provider that offers a model. The dropdown
      // lists each model once; the full list tells which backends offer it.
      const allModelOptions = componentModels[componentKey] || [];
      const seenModelIds = new Set<string>();
      const modelOptions = allModelOptions.filter((option) => {
        if (seenModelIds.has(option.id)) return false;
        seenModelIds.add(option.id);
        return true;
      });

      // Every component — LLM, embedding, vector store, reranker, custom — uses the
      // isCustomComponent path: model dropdown + backend dropdown, with credential
      // fields when the provider schema defines them.
      fields.push({
        key: component.type as keyof ServiceConfig,
        label: component.name || component.type,
        options: modelOptions,
        isModelFirst: modelOptions.length > 0,
        isCustomComponent: true,
        providerOptions: component.providers.map((p) => ({
          id: p.id,
          text: p.name,
        })),
        modelsWithProviders: allModelOptions,
        deployComponent: component,
      });
    });

    return fields;
  }, [
    selectedServiceConfig,
    deployOptions.components,
    serviceVersionOptions,
    componentModels,
    selectedServiceId,
    runtime,
  ]);

  // isLoadingOptions is the flow's deploy-options/schema loading flag.
  const showOptionsLoading =
    hasComponents && !hasComponentModelsError && isLoadingOptions;

  // Every component has its own loading flag. Never use an empty model list as a
  // proxy for "still loading" — a schema that has no model property legitimately
  // returns zero model options.
  const dynamicComponents = useMemo(
    () => deployOptions.components.filter((c) => c.providers.length > 0),
    [deployOptions.components],
  );
  const isLoadingDynamicOptions =
    !!selectedServiceId &&
    !hasComponentModelsError &&
    dynamicComponents.some(
      (c) =>
        !!componentModelsLoading[`${selectedServiceId}:${c.type}:${runtime}`],
    );

  const providerParamsByType = useMemo(() => {
    if (!selectedServiceId) return {};
    // Store key format: "serviceId:componentType:providerId:runtime"
    // Extract only keys matching this service and the active runtime.
    const prefix = `${selectedServiceId}:`;
    const runtimeSuffix = `:${runtime}`;
    const result: Record<string, Record<string, ProviderSchema>> = {};
    for (const [storeKey, schema] of Object.entries(providerSchemas)) {
      if (!storeKey.startsWith(prefix) || !storeKey.endsWith(runtimeSuffix))
        continue;
      // Strip serviceId prefix and :runtime suffix to get "componentType:providerId"
      const middle = storeKey.slice(prefix.length, -runtimeSuffix.length);
      const colonIdx = middle.indexOf(":");
      if (colonIdx === -1) continue;
      const componentType = middle.slice(0, colonIdx);
      const providerId = middle.slice(colonIdx + 1);
      result[componentType] ??= {};
      result[componentType][providerId] = schema;
    }
    return result;
  }, [selectedServiceId, providerSchemas, runtime]);

  const handleServiceChange = (serviceId: string, updated: ServiceConfig) => {
    onChange({ services: { ...formData.services, [serviceId]: updated } });
  };

  // Build the single-item services array for SharedStepTwo
  const serviceItems = useMemo((): SharedStepTwoServiceItem[] => {
    if (!selectedServiceId || !selectedServiceConfig) return [];
    return [
      {
        serviceId: selectedServiceId,
        serviceName: deployOptions.name,
        config: selectedServiceConfig,
        description: serviceDescription ?? "",
        fields: serviceFields,
        // No dedicated inference-backend flow: every component is a custom component.
        inferenceComponent: null,
        serviceSchema: serviceSchema ?? null,
        llmModelsWithProviders: [],
      },
    ];
  }, [
    selectedServiceId,
    selectedServiceConfig,
    deployOptions.name,
    serviceDescription,
    serviceFields,
    serviceSchema,
  ]);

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

      {hasComponentModelsError && (
        <InlineNotification
          kind="error"
          title={`Failed to load configurations of ${failedComponentNames.join(", ")}.`}
          subtitle="Cancel and reopen to try again."
          lowContrast
          hideCloseButton
        />
      )}

      {showOptionsLoading || isLoadingDynamicOptions ? (
        <div className={styles.skeletonContent}>
          <SkeletonText width="50%" className={styles.skeletonHeading} />
          <SkeletonText lineCount={3} />
          <SkeletonText width="50%" className={styles.skeletonHeading} />
          <SkeletonText lineCount={3} />
        </div>
      ) : (
        <div className={styles.formSection}>
          <SharedStepTwo
            services={serviceItems}
            providerParamsByType={providerParamsByType}
            onChange={handleServiceChange}
            onEditingChange={onEditingChange}
          />
        </div>
      )}
    </>
  );
};
