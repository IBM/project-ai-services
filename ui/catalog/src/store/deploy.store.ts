import { create } from "zustand";
import { persist, createJSONStorage } from "zustand/middleware";
import type {
  ArchitectureSummary,
  ServiceSummary,
  ArchitectureDetailsResponse,
  DeployOptionsResponse,
  ModelDeployOptions,
  ProviderSchema,
  ModelOption,
} from "@/types/api.types";

interface ProviderModelsCache {
  data: ModelOption[];
  fetchedAt: number;
}

interface ProviderParamsCache {
  data: ProviderSchema;
  fetchedAt: number;
}

export interface ServiceParamsCache {
  data: ProviderSchema;
  fetchedAt: number;
}

interface DeployOptionsCache {
  data: DeployOptionsResponse;
  fetchedAt: number;
}

interface ModelDeployOptionsCache {
  data: ModelDeployOptions;
  fetchedAt: number;
}

interface DeployState {
  // Cache version for invalidating stale schemas
  cacheVersion: string;

  // Architectures - persisted with 30-minute cache
  architectures: ArchitectureSummary[];
  selectedArchitectureId: string | null;
  architecturesLoading: boolean;
  architecturesError: string | null;
  architecturesFetchedAt: number | null;

  // Services - persisted with 30-minute cache
  serviceSummaries: ServiceSummary[];
  serviceSummariesLoading: boolean;
  serviceSummariesError: string | null;
  serviceSummariesFetchedAt: number | null;

  // Architecture details - persisted with 30-minute cache
  architectureDetails: ArchitectureDetailsResponse | null;
  architectureDetailsLoading: boolean;
  architectureDetailsError: string | null;
  architectureDetailsFetchedAt: number | null;

  // Deploy options - persisted with 15-minute cache, keyed by "architectureId:runtime"
  deployOptions: Record<string, DeployOptionsCache>;
  deployOptionsLoading: boolean;
  deployOptionsError: string | null;

  // Persisted, 15-min TTL, keyed "modelId:runtime" ("remote" when no runtime)
  modelDeployOptions: Record<string, ModelDeployOptionsCache>;

  // Persisted, 1-hour TTL, keyed by schema URL
  modelProviderSchemas: Record<string, ProviderParamsCache>;

  // Provider params cache - persisted with 1-hour cache, keyed by "runtime:componentType:providerId"
  providerParams: Record<string, ProviderParamsCache>;
  // Provider params error map - keyed "runtime:componentType:providerId", absent means loading or cached
  providerParamsError: Record<string, string>;

  // Service params cache - persisted with 1-hour cache, keyed by "runtime:serviceId"
  serviceParams: Record<string, ServiceParamsCache>;

  // Service params error map - keyed by "runtime:serviceId", absent means loading or cached
  serviceParamsError: Record<string, string>;

  // Models of Model Management providers, keyed "runtime:componentType:providerId" — not persisted
  providerModels: Record<string, ProviderModelsCache>;
  setProviderModels: (
    componentType: string,
    providerId: string,
    runtime: string,
    models: ModelOption[],
  ) => void;
  getProviderModels: (
    componentType: string,
    providerId: string,
    runtime: string,
  ) => ModelOption[] | null;
  isProviderModelsStale: (
    componentType: string,
    providerId: string,
    runtime: string,
  ) => boolean;

  // Model options for global components, keyed by "runtime:componentType" — not persisted
  globalComponentModels: Record<string, ModelOption[]>;
  setGlobalComponentModels: (
    componentType: string,
    runtime: string,
    models: ModelOption[],
  ) => void;
  getGlobalComponentModels: (
    componentType: string,
    runtime: string,
  ) => ModelOption[];

  // Architecture actions
  setArchitectures: (data: ArchitectureSummary[]) => void;
  setSelectedArchitectureId: (id: string | null) => void;
  setArchitecturesLoading: (loading: boolean) => void;
  setArchitecturesError: (error: string | null) => void;
  clearArchitectures: () => void;

  // Service summaries actions
  setServiceSummaries: (data: ServiceSummary[]) => void;
  setServiceSummariesLoading: (loading: boolean) => void;
  setServiceSummariesError: (error: string | null) => void;
  getServiceDescription: (serviceId: string) => string;
  clearServiceSummaries: () => void;

  // Architecture details actions
  setArchitectureDetails: (data: ArchitectureDetailsResponse) => void;
  setArchitectureDetailsLoading: (loading: boolean) => void;
  setArchitectureDetailsError: (error: string | null) => void;
  clearArchitectureDetails: () => void;

  // Deploy options actions
  setDeployOptions: (
    architectureId: string,
    runtime: string,
    data: DeployOptionsResponse,
  ) => void;
  getDeployOptions: (
    architectureId: string,
    runtime: string,
  ) => DeployOptionsResponse | null;
  setDeployOptionsLoading: (loading: boolean) => void;
  setDeployOptionsError: (error: string | null) => void;
  clearDeployOptions: () => void;

  // Model deploy options actions
  setModelDeployOptions: (
    modelId: string,
    runtime: string,
    data: ModelDeployOptions,
  ) => void;

  // Model provider schema actions
  setModelProviderSchema: (schemaUrl: string, data: ProviderSchema) => void;

  // Provider params actions
  setProviderParams: (
    componentType: string,
    providerId: string,
    runtime: string,
    data: ProviderSchema,
  ) => void;
  getProviderParams: (
    componentType: string,
    providerId: string,
    runtime: string,
  ) => ProviderSchema | null;
  setProviderParamsError: (
    componentType: string,
    providerId: string,
    runtime: string,
    error: string,
  ) => void;
  clearProviderParamsError: (
    componentType: string,
    providerId: string,
    runtime: string,
  ) => void;
  clearProviderParams: () => void;

  // Service params actions
  setServiceParams: (
    serviceId: string,
    runtime: string,
    data: ProviderSchema,
  ) => void;
  getServiceParams: (
    serviceId: string,
    runtime: string,
  ) => ProviderSchema | null;
  setServiceParamsError: (
    serviceId: string,
    runtime: string,
    error: string,
  ) => void;
  clearServiceParamsError: (serviceId: string, runtime: string) => void;
  clearServiceParams: () => void;

  // Check if cache is stale
  isArchitecturesStale: () => boolean;
  isServiceSummariesStale: () => boolean;
  isArchitectureDetailsStale: () => boolean;
  isDeployOptionsStale: (architectureId: string, runtime: string) => boolean;
  isModelDeployOptionsStale: (modelId: string, runtime: string) => boolean;
  isModelProviderSchemaStale: (schemaUrl: string) => boolean;
  isProviderParamsStale: (
    componentType: string,
    providerId: string,
    runtime: string,
  ) => boolean;
  isServiceParamsStale: (serviceId: string, runtime: string) => boolean;

  // Clear all deploy store data
  clearAll: () => void;

  // Initialize store and validate cache version
  initialize: () => void;
}

// Cache version - increment when making breaking changes to cached data structure
const CACHE_VERSION = "1.0.0";

// Cache durations
const CATALOG_CACHE_DURATION = 30 * 60 * 1000; // 30 minutes for catalog metadata
const DEPLOY_OPTIONS_CACHE_DURATION = 15 * 60 * 1000; // 15 minutes for deploy options
const PARAMS_CACHE_DURATION = 60 * 60 * 1000; // 1 hour for provider/service params

export const useDeployStore = create<DeployState>()(
  persist(
    (set, get) => ({
      // Cache version
      cacheVersion: CACHE_VERSION,

      // Architectures state
      architectures: [],
      selectedArchitectureId: null,
      architecturesLoading: false,
      architecturesError: null,
      architecturesFetchedAt: null,

      // Service summaries state
      serviceSummaries: [],
      serviceSummariesLoading: false,
      serviceSummariesError: null,
      serviceSummariesFetchedAt: null,

      // Architecture details state
      architectureDetails: null,
      architectureDetailsLoading: false,
      architectureDetailsError: null,
      architectureDetailsFetchedAt: null,

      // Deploy options state
      deployOptions: {},
      deployOptionsLoading: false,
      deployOptionsError: null,

      // Model deploy options and provider schemas
      modelDeployOptions: {},
      modelProviderSchemas: {},

      // Provider params state
      providerParams: {},
      providerParamsError: {},

      // Service params state
      serviceParams: {},
      serviceParamsError: {},

      // Model Management provider models (not persisted)
      providerModels: {},
      setProviderModels: (componentType, providerId, runtime, models) => {
        const key = `${runtime}:${componentType}:${providerId}`;
        set((state) => {
          const { [key]: _removed, ...remainingErrors } =
            state.providerParamsError;
          return {
            providerModels: {
              ...state.providerModels,
              [key]: { data: models, fetchedAt: Date.now() },
            },
            providerParamsError: remainingErrors,
          };
        });
      },
      getProviderModels: (componentType, providerId, runtime) =>
        get().providerModels[`${runtime}:${componentType}:${providerId}`]
          ?.data ?? null,
      isProviderModelsStale: (componentType, providerId, runtime) => {
        const cached =
          get().providerModels[`${runtime}:${componentType}:${providerId}`];
        if (!cached || !cached.fetchedAt) return true;
        return Date.now() - cached.fetchedAt > PARAMS_CACHE_DURATION;
      },

      // Global component model options (not persisted)
      globalComponentModels: {},
      setGlobalComponentModels: (componentType, runtime, models) =>
        set((state) => ({
          globalComponentModels: {
            ...state.globalComponentModels,
            [`${runtime}:${componentType}`]: models,
          },
        })),
      getGlobalComponentModels: (componentType, runtime) =>
        get().globalComponentModels[`${runtime}:${componentType}`] || [],

      // Architectures actions
      setArchitectures: (data) =>
        set({
          architectures: data,
          selectedArchitectureId: data.length > 0 ? data[0].id : null,
          architecturesError: null,
          architecturesLoading: false,
          architecturesFetchedAt: Date.now(),
        }),

      setSelectedArchitectureId: (id) => set({ selectedArchitectureId: id }),

      setArchitecturesLoading: (loading) =>
        set({ architecturesLoading: loading }),

      setArchitecturesError: (error) =>
        set({ architecturesError: error, architecturesLoading: false }),

      clearArchitectures: () =>
        set({
          architectures: [],
          selectedArchitectureId: null,
          architecturesError: null,
        }),

      // Service summaries actions
      setServiceSummaries: (data) =>
        set({
          serviceSummaries: data,
          serviceSummariesError: null,
          serviceSummariesLoading: false,
          serviceSummariesFetchedAt: Date.now(),
        }),

      setServiceSummariesLoading: (loading) =>
        set({ serviceSummariesLoading: loading }),

      setServiceSummariesError: (error) =>
        set({ serviceSummariesError: error, serviceSummariesLoading: false }),

      getServiceDescription: (serviceId) => {
        const service = get().serviceSummaries.find((s) => s.id === serviceId);
        return service?.description || "";
      },

      clearServiceSummaries: () =>
        set({
          serviceSummaries: [],
          serviceSummariesError: null,
          serviceSummariesFetchedAt: null,
        }),

      // Architecture details actions
      setArchitectureDetails: (data) =>
        set({
          architectureDetails: data,
          architectureDetailsError: null,
          architectureDetailsLoading: false,
          architectureDetailsFetchedAt: Date.now(),
        }),

      setArchitectureDetailsLoading: (loading) =>
        set({ architectureDetailsLoading: loading }),

      setArchitectureDetailsError: (error) =>
        set({
          architectureDetailsError: error,
          architectureDetailsLoading: false,
        }),

      clearArchitectureDetails: () =>
        set({
          architectureDetails: null,
          architectureDetailsError: null,
          architectureDetailsFetchedAt: null,
        }),

      // Deploy options actions — keyed by "architectureId:runtime"
      setDeployOptions: (architectureId, runtime, data) => {
        const key = `${architectureId}:${runtime}`;
        set((state) => ({
          deployOptions: {
            ...state.deployOptions,
            [key]: {
              data,
              fetchedAt: Date.now(),
            },
          },
          deployOptionsError: null,
          deployOptionsLoading: false,
        }));
      },

      getDeployOptions: (architectureId, runtime) => {
        const cached = get().deployOptions[`${architectureId}:${runtime}`];
        return cached ? cached.data : null;
      },

      setDeployOptionsLoading: (loading) =>
        set({ deployOptionsLoading: loading }),

      setDeployOptionsError: (error) =>
        set({ deployOptionsError: error, deployOptionsLoading: false }),

      clearDeployOptions: () =>
        set({
          deployOptions: {},
          deployOptionsError: null,
        }),

      // Model deploy options actions — keyed by "modelId:runtime"
      setModelDeployOptions: (modelId, runtime, data) =>
        set((state) => ({
          modelDeployOptions: {
            ...state.modelDeployOptions,
            [`${modelId}:${runtime}`]: { data, fetchedAt: Date.now() },
          },
        })),

      // Model provider schema actions — keyed by schema URL
      setModelProviderSchema: (schemaUrl, data) =>
        set((state) => ({
          modelProviderSchemas: {
            ...state.modelProviderSchemas,
            [schemaUrl]: { data, fetchedAt: Date.now() },
          },
        })),

      // Provider params actions — keyed by "runtime:componentType:providerId"
      setProviderParams: (componentType, providerId, runtime, data) => {
        const key = `${runtime}:${componentType}:${providerId}`;
        set((state) => {
          const { [key]: _removed, ...remainingErrors } =
            state.providerParamsError;
          return {
            providerParams: {
              ...state.providerParams,
              [key]: { data, fetchedAt: Date.now() },
            },
            providerParamsError: remainingErrors,
          };
        });
      },

      getProviderParams: (componentType, providerId, runtime) => {
        const key = `${runtime}:${componentType}:${providerId}`;
        const cached = get().providerParams[key];
        return cached ? cached.data : null;
      },

      setProviderParamsError: (componentType, providerId, runtime, error) => {
        const key = `${runtime}:${componentType}:${providerId}`;
        set((state) => ({
          providerParamsError: { ...state.providerParamsError, [key]: error },
        }));
      },

      clearProviderParamsError: (componentType, providerId, runtime) => {
        const key = `${runtime}:${componentType}:${providerId}`;
        set((state) => {
          const { [key]: _removed, ...rest } = state.providerParamsError;
          return { providerParamsError: rest };
        });
      },

      clearProviderParams: () =>
        set({
          providerParams: {},
          providerModels: {},
          providerParamsError: {},
        }),

      // Service params actions — keyed by "runtime:serviceId"
      setServiceParams: (serviceId, runtime, data) => {
        const key = `${runtime}:${serviceId}`;
        set((state) => {
          const { [key]: _removed, ...remainingErrors } =
            state.serviceParamsError;
          return {
            serviceParams: {
              ...state.serviceParams,
              [key]: { data, fetchedAt: Date.now() },
            },
            serviceParamsError: remainingErrors,
          };
        });
      },

      getServiceParams: (serviceId, runtime) => {
        const cached = get().serviceParams[`${runtime}:${serviceId}`];
        return cached ? cached.data : null;
      },

      setServiceParamsError: (serviceId, runtime, error) => {
        const key = `${runtime}:${serviceId}`;
        set((state) => ({
          serviceParamsError: {
            ...state.serviceParamsError,
            [key]: error,
          },
        }));
      },

      clearServiceParamsError: (serviceId, runtime) => {
        const key = `${runtime}:${serviceId}`;
        set((state) => {
          const { [key]: _removed, ...rest } = state.serviceParamsError;
          return { serviceParamsError: rest };
        });
      },

      clearServiceParams: () =>
        set({ serviceParams: {}, serviceParamsError: {} }),

      // Cache staleness checks

      isArchitecturesStale: () => {
        const { architecturesFetchedAt } = get();
        if (!architecturesFetchedAt) return true;
        return Date.now() - architecturesFetchedAt > CATALOG_CACHE_DURATION;
      },

      isServiceSummariesStale: () => {
        const { serviceSummariesFetchedAt } = get();
        if (!serviceSummariesFetchedAt) return true;
        return Date.now() - serviceSummariesFetchedAt > CATALOG_CACHE_DURATION;
      },

      isArchitectureDetailsStale: () => {
        const { architectureDetailsFetchedAt } = get();
        if (!architectureDetailsFetchedAt) return true;
        return (
          Date.now() - architectureDetailsFetchedAt > CATALOG_CACHE_DURATION
        );
      },

      isDeployOptionsStale: (architectureId, runtime) => {
        const cached = get().deployOptions[`${architectureId}:${runtime}`];
        if (!cached || !cached.fetchedAt) return true;
        return Date.now() - cached.fetchedAt > DEPLOY_OPTIONS_CACHE_DURATION;
      },

      isModelDeployOptionsStale: (modelId, runtime) => {
        const cached = get().modelDeployOptions[`${modelId}:${runtime}`];
        if (!cached || !cached.fetchedAt) return true;
        return Date.now() - cached.fetchedAt > DEPLOY_OPTIONS_CACHE_DURATION;
      },

      isModelProviderSchemaStale: (schemaUrl) => {
        const cached = get().modelProviderSchemas[schemaUrl];
        if (!cached || !cached.fetchedAt) return true;
        return Date.now() - cached.fetchedAt > PARAMS_CACHE_DURATION;
      },

      isProviderParamsStale: (componentType, providerId, runtime) => {
        const key = `${runtime}:${componentType}:${providerId}`;
        const cached = get().providerParams[key];
        if (!cached || !cached.fetchedAt) return true;
        return Date.now() - cached.fetchedAt > PARAMS_CACHE_DURATION;
      },

      isServiceParamsStale: (serviceId, runtime) => {
        const cached = get().serviceParams[`${runtime}:${serviceId}`];
        if (!cached || !cached.fetchedAt) return true;
        return Date.now() - cached.fetchedAt > PARAMS_CACHE_DURATION;
      },

      // Clear all deploy store data
      clearAll: () => {
        set({
          cacheVersion: CACHE_VERSION,
          architectures: [],
          architecturesLoading: false,
          selectedArchitectureId: null,
          architecturesError: null,
          architecturesFetchedAt: null,
          serviceSummaries: [],
          serviceSummariesLoading: false,
          serviceSummariesError: null,
          serviceSummariesFetchedAt: null,
          architectureDetails: null,
          architectureDetailsLoading: false,
          architectureDetailsError: null,
          architectureDetailsFetchedAt: null,
          deployOptions: {},
          deployOptionsLoading: false,
          deployOptionsError: null,
          modelDeployOptions: {},
          modelProviderSchemas: {},
          providerParams: {},
          providerParamsError: {},
          providerModels: {},
          serviceParams: {},
          serviceParamsError: {},
          globalComponentModels: {},
        });
      },

      // Initialize store and validate cache version at runtime
      initialize: () => {
        const state = get();
        // If cache version doesn't match current version, clear all cached data
        // This handles cases where the app is updated without a page reload
        if (state.cacheVersion !== CACHE_VERSION) {
          console.warn(
            `Cache version mismatch: expected ${CACHE_VERSION}, found ${state.cacheVersion}. Clearing cache.`,
          );
          get().clearAll();
        }
      },
    }),
    {
      name: "deploy-storage",
      storage: createJSONStorage(() => localStorage),
      partialize: (state) => ({
        // Persist configuration data with timestamps for cache invalidation
        cacheVersion: state.cacheVersion,
        architectures: state.architectures,
        selectedArchitectureId: state.selectedArchitectureId,
        architecturesFetchedAt: state.architecturesFetchedAt,
        serviceSummaries: state.serviceSummaries,
        serviceSummariesFetchedAt: state.serviceSummariesFetchedAt,
        architectureDetails: state.architectureDetails,
        architectureDetailsFetchedAt: state.architectureDetailsFetchedAt,
        deployOptions: state.deployOptions,
        modelDeployOptions: state.modelDeployOptions,
        modelProviderSchemas: state.modelProviderSchemas,
        providerParams: state.providerParams,
        // providerParamsError and serviceParamsError are intentionally not persisted — errors are transient
        serviceParams: state.serviceParams,
      }),
      // Version check: clear cache if version mismatch
      version: 1,
      migrate: (persistedState: unknown) => {
        // If cache version doesn't match, clear all cached data
        const state = persistedState as { cacheVersion?: string } | null;
        if (state?.cacheVersion !== CACHE_VERSION) {
          return {
            cacheVersion: CACHE_VERSION,
            architectures: [],
            selectedArchitectureId: null,
            architecturesFetchedAt: null,
            serviceSummaries: [],
            serviceSummariesFetchedAt: null,
            architectureDetails: null,
            architectureDetailsFetchedAt: null,
            deployOptions: {},
            modelDeployOptions: {},
            modelProviderSchemas: {},
            providerParams: {},
            serviceParams: {},
          };
        }
        return persistedState;
      },
    },
  ),
);
