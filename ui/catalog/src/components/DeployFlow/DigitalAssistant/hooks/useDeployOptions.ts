import { useEffect, useRef, useState } from "react";
import { useDeployStore } from "@/store/deploy.store";
import type {
  DeployOptionsComponent,
  ModelOption,
  Provider,
  ProviderSchema,
} from "@/types/api.types";
import {
  fetchDeployOptions,
  fetchProviderModels,
  fetchProviderSchema,
  fetchServiceSchemaParams,
} from "@/api/applications.api";
import {
  hasProviderSchema,
  isModelProvider,
} from "@/components/DeployFlow/Shared/utils/modelComponent";
import { dedupe } from "@/utils/requestManager";
import { WORKER_RUNTIME_LABELS } from "@/constants";
import { getKnowledgeBaseComponents } from "../utils/knowledgeBase";

// Fetches deploy options and all component provider schemas eagerly on mount for both runtimes.
// Failed schemas are skipped; reopening the tearsheet re-triggers them.
// StepOne warns if any are still missing.
export const useDeployOptions = (open: boolean, runtime: string) => {
  const {
    selectedArchitectureId,
    getDeployOptions,
    deployOptionsLoading,
    deployOptionsError,
    isDeployOptionsStale,
    setDeployOptions,
    setDeployOptionsLoading,
    setDeployOptionsError,
    getProviderParams,
    setProviderParams,
    getProviderModels,
    setProviderModels,
    isProviderModelsStale,
    setProviderParamsError,
    clearProviderParamsError,
    isProviderParamsStale,
    getServiceParams,
    setServiceParams,
    setServiceParamsError,
    clearServiceParamsError,
    isServiceParamsStale,
    setGlobalComponentModels,
  } = useDeployStore();

  // Tracks keys currently in-flight so StepOne can distinguish loading from failed.
  const inFlightKeys = useRef<Set<string>>(new Set());
  const [inflightCount, setInflightCount] = useState(0);

  // Deploy options for the active runtime
  const deployOptions = selectedArchitectureId
    ? getDeployOptions(selectedArchitectureId, runtime)
    : null;

  const shouldBeLoading =
    !!selectedArchitectureId &&
    !deployOptions &&
    !deployOptionsError &&
    !deployOptionsLoading;

  // Step 1 — fetch deploy options for BOTH runtimes eagerly so switching tiles is instant.
  useEffect(() => {
    if (!open || !selectedArchitectureId) return;

    Object.keys(WORKER_RUNTIME_LABELS).forEach((rt) => {
      const isStale = isDeployOptionsStale(selectedArchitectureId, rt);
      const cached = getDeployOptions(selectedArchitectureId, rt);

      if ((!cached || isStale) && !deployOptionsLoading) {
        setDeployOptionsLoading(true);
        setDeployOptionsError(null);

        const requestKey = `deployOptions:${selectedArchitectureId}:${rt}`;
        dedupe(requestKey, () => fetchDeployOptions(selectedArchitectureId, rt))
          .then((data) => {
            useDeployStore
              .getState()
              .setDeployOptions(selectedArchitectureId, rt, data);
          })
          .catch((err) => {
            // Only surface the error for the active runtime
            if (rt === runtime) {
              setDeployOptionsError(
                err instanceof Error
                  ? err.message
                  : "Failed to load deploy options",
              );
            }
          });
      }
    });
  }, [
    open,
    selectedArchitectureId,
    runtime,
    deployOptionsLoading,
    isDeployOptionsStale,
    getDeployOptions,
    setDeployOptions,
    setDeployOptionsLoading,
    setDeployOptionsError,
  ]);

  // Step 2 — eagerly fetch all provider schemas once deploy options land for the active runtime.
  // In-flight tracking is scoped to global-component providers only — those are the schemas
  // StepOne reads. Service-component and service-level schemas are fetched in the background.
  useEffect(() => {
    if (!open || !deployOptions) return;

    const seen = new Set<string>();
    const globalPairs: Array<{ componentType: string; providerId: string }> =
      [];
    const backgroundPairs: Array<{
      componentType: string;
      providerId: string;
    }> = [];

    // Remembers which component and provider each pair came from, so model
    // providers can load their models from `models.url` instead of the schema API.
    const sources = new Map<
      string,
      { component: DeployOptionsComponent; provider: Provider }
    >();
    const remember = (
      component: DeployOptionsComponent,
      provider: Provider,
    ) => {
      const key = `${component.type}:${provider.id}`;
      // The same pair can be declared by several services; the first declaration wins.
      if (!sources.has(key)) sources.set(key, { component, provider });
    };
    const getModelProviderSource = (
      componentType: string,
      providerId: string,
    ) => {
      const source = sources.get(`${componentType}:${providerId}`);
      return source && isModelProvider(source.component, source.provider)
        ? source.provider
        : null;
    };
    // Fallback error message: model providers load their models from `models.url`,
    // so point at the models rather than the schema.
    const getLoadErrorMessage = (componentType: string, providerId: string) =>
      getModelProviderSource(componentType, providerId)
        ? "Failed to load models"
        : "Failed to load schema";

    // Loads a provider. Model providers take their models from `models.url` (stored
    // in `providerModels`) and only call the schema API when they declare a schema
    // URL, in which case the schema is returned; otherwise null. Every other provider
    // is unchanged and always returns its schema.
    const loadProvider = async (
      componentType: string,
      providerId: string,
    ): Promise<ProviderSchema | null> => {
      const modelProvider = getModelProviderSource(componentType, providerId);
      if (!modelProvider) {
        return fetchProviderSchema(componentType, providerId, runtime);
      }
      const [models, schema] = await Promise.all([
        fetchProviderModels(modelProvider),
        hasProviderSchema(modelProvider)
          ? fetchProviderSchema(componentType, providerId, runtime)
          : Promise.resolve(null),
      ]);
      setProviderModels(componentType, providerId, runtime, models);
      return schema;
    };

    // Models a provider offers: its `models.url` list for model providers. Other
    // providers (vector store) offer no models.
    const getProviderModelOptions = (
      componentType: string,
      providerId: string,
    ): ModelOption[] =>
      getModelProviderSource(componentType, providerId)
        ? (getProviderModels(componentType, providerId, runtime) ?? [])
        : [];

    // True when the provider still has to be fetched (nothing cached, stale, or errored).
    const needsFetch = ({
      componentType,
      providerId,
    }: {
      componentType: string;
      providerId: string;
    }) => {
      const hasError =
        !!useDeployStore.getState().providerParamsError[
          `${runtime}:${componentType}:${providerId}`
        ];
      if (hasError) return true;

      const paramsCached =
        !!getProviderParams(componentType, providerId, runtime) &&
        !isProviderParamsStale(componentType, providerId, runtime);

      const modelProvider = getModelProviderSource(componentType, providerId);
      if (!modelProvider) return !paramsCached;

      const modelsCached =
        !!getProviderModels(componentType, providerId, runtime) &&
        !isProviderModelsStale(componentType, providerId, runtime);
      return (
        !modelsCached || (hasProviderSchema(modelProvider) && !paramsCached)
      );
    };

    const visitGlobal = (componentType: string, providerId: string) => {
      const key = `${componentType}:${providerId}`;
      if (!seen.has(key)) {
        seen.add(key);
        globalPairs.push({ componentType, providerId });
      }
    };

    const visitBackground = (componentType: string, providerId: string) => {
      const key = `${componentType}:${providerId}`;
      if (!seen.has(key)) {
        seen.add(key);
        backgroundPairs.push({ componentType, providerId });
      }
    };

    // Global components (vector_store, embedding) + reranker (used in Knowledge Base)
    // are fetched eagerly so their models are available for the Knowledge Base dropdowns.
    const kbComponents = getKnowledgeBaseComponents(deployOptions);

    kbComponents.forEach((c) =>
      c.providers.forEach((p) => {
        remember(c, p);
        visitGlobal(c.type, p.id);
      }),
    );
    deployOptions.services.forEach((s) =>
      s.components.forEach((c) =>
        c.providers.forEach((p) => {
          remember(c, p);
          visitBackground(c.type, p.id);
        }),
      ),
    );

    const globalPairsToFetch = globalPairs.filter(needsFetch);

    const backgroundPairsToFetch = backgroundPairs.filter(needsFetch);

    // Collect services that need their service-level schema fetched. Only services
    // that declare a schema URL have one; the rest take no service-level params.
    const servicesToFetch = deployOptions.services.filter((service) => {
      if (!service.schema) return false;
      const cached = getServiceParams(service.id, runtime);
      const hasError =
        !!useDeployStore.getState().serviceParamsError[
          `${runtime}:${service.id}`
        ];
      return !cached || isServiceParamsStale(service.id, runtime) || hasError;
    });
    // Keep name consistent with the early-exit length check below
    const serviceIdsToFetch = servicesToFetch.map((s) => s.id);

    // No fetches needed — build model lists from cache; no .finally callbacks will fire.
    if (globalPairsToFetch.length === 0) {
      const modelsByType: Record<string, ModelOption[]> = {};
      kbComponents.forEach((component) => {
        modelsByType[component.type] = [];
        component.providers.forEach((provider) => {
          modelsByType[component.type].push(
            ...getProviderModelOptions(component.type, provider.id),
          );
        });
      });
      Object.entries(modelsByType).forEach(([ct, models]) => {
        setGlobalComponentModels(ct, runtime, models);
      });
    }

    if (
      globalPairsToFetch.length === 0 &&
      backgroundPairsToFetch.length === 0 &&
      serviceIdsToFetch.length === 0
    )
      return;

    const markDone = (key: string) => {
      inFlightKeys.current.delete(key);
      setInflightCount(inFlightKeys.current.size);
    };

    // Only global-component pairs enter the in-flight set so isProviderParamsLoading
    // reflects only what StepOne needs, not the full schema set.
    globalPairsToFetch.forEach(({ componentType, providerId }) => {
      inFlightKeys.current.add(`${componentType}:${providerId}`);
    });
    setInflightCount(inFlightKeys.current.size);

    // Collects the resolved models of global components to build model lists once all settle.
    const globalModelResults: Array<{
      componentType: string;
      models: ModelOption[];
    }> = [];

    void Promise.allSettled([
      ...globalPairsToFetch.map(({ componentType, providerId }) => {
        const key = `${componentType}:${providerId}`;
        // Clear any stale error before retrying so the banner doesn't flash while in-flight
        clearProviderParamsError(componentType, providerId, runtime);
        return dedupe(`providerParams:${runtime}:${key}`, () =>
          loadProvider(componentType, providerId),
        )
          .then((schema) => {
            if (schema) {
              setProviderParams(componentType, providerId, runtime, schema);
            }
            globalModelResults.push({
              componentType,
              models: getProviderModelOptions(componentType, providerId),
            });
          })
          .catch((err) => {
            setProviderParamsError(
              componentType,
              providerId,
              runtime,
              err instanceof Error
                ? err.message
                : getLoadErrorMessage(componentType, providerId),
            );
            globalModelResults.push({ componentType, models: [] });
          })
          .finally(() => {
            markDone(key);
            // Once all global providers have settled, build model lists per component type.
            if (inFlightKeys.current.size === 0) {
              const modelsByType: Record<string, ModelOption[]> = {};
              globalModelResults.forEach(({ componentType: ct, models }) => {
                if (!modelsByType[ct]) modelsByType[ct] = [];
                modelsByType[ct].push(...models);
              });
              Object.entries(modelsByType).forEach(([ct, models]) => {
                setGlobalComponentModels(ct, runtime, models);
              });
            }
          });
      }),
      ...backgroundPairsToFetch.map(({ componentType, providerId }) => {
        const key = `${componentType}:${providerId}`;
        clearProviderParamsError(componentType, providerId, runtime);
        return dedupe(`providerParams:${runtime}:${key}`, () =>
          loadProvider(componentType, providerId),
        )
          .then((schema) => {
            if (schema) {
              setProviderParams(componentType, providerId, runtime, schema);
            }
          })
          .catch((err) => {
            setProviderParamsError(
              componentType,
              providerId,
              runtime,
              err instanceof Error
                ? err.message
                : getLoadErrorMessage(componentType, providerId),
            );
          });
      }),
      ...servicesToFetch.map((service) => {
        clearServiceParamsError(service.id, runtime);
        // The schema URL is declared in deploy-options (may coexist with components).
        return dedupe(`serviceParams:${runtime}:${service.id}:schema`, () =>
          fetchServiceSchemaParams(service.schema!),
        )
          .then((data) => {
            setServiceParams(service.id, runtime, data);
          })
          .catch((err) => {
            setServiceParamsError(
              service.id,
              runtime,
              err instanceof Error
                ? err.message
                : "Failed to load service schema",
            );
          });
      }),
    ]);
  }, [
    open,
    runtime,
    deployOptions,
    getProviderParams,
    setProviderParams,
    getProviderModels,
    setProviderModels,
    isProviderModelsStale,
    setProviderParamsError,
    clearProviderParamsError,
    isProviderParamsStale,
    getServiceParams,
    setServiceParams,
    setServiceParamsError,
    clearServiceParamsError,
    isServiceParamsStale,
    setGlobalComponentModels,
  ]);

  const isProviderParamsLoading = inflightCount > 0;

  return {
    deployOptions,
    isLoading: deployOptionsLoading || shouldBeLoading,
    isProviderParamsLoading,
    error: deployOptionsError,
  };
};
