import type {
  DeployOptionsLink,
  ModelDeployProfile,
  ModelRecommendation,
  ResourcesLike,
} from "@/types/api.types";
import type { ComponentConfig } from "../types";
import { isModelProvider, usesExistingInstance } from "./modelComponent";
import type { ProviderResourceEntry } from "./resources";

interface ResourceEntryProvider {
  id: string;
  resources?: ResourcesLike;
  models?: DeployOptionsLink;
  recommendations?: ModelRecommendation[];
}

/** One selected component of a deployment, as the resource calculation sees it. */
export interface ResourceEntry {
  componentType: string;
  /** Category of the deploy-options component the provider belongs to. */
  category?: string;
  provider: ResourceEntryProvider;
  config: ComponentConfig;
  /**
   * Key the component is de-duplicated under when no model profile is resolved
   * (non-model components, or a model whose profiles could not be loaded).
   */
  fallbackKey: string;
}

export interface ModelProfileRequest {
  providerId: string;
  model: string;
}

/** Returns the profiles of a model on a provider, or [] when unknown or not loaded. */
export type GetModelProfiles = (
  providerId: string,
  model: string,
) => ModelDeployProfile[];

const getSelectedModel = (config: ComponentConfig): string | undefined => {
  const model = config.params?.model;
  return typeof model === "string" && model !== "" ? model : undefined;
};

/** True when the entry is a new deployment of a model served by Model Management. */
const isNewLocalModel = (entry: ResourceEntry): boolean =>
  !usesExistingInstance(entry.config) &&
  !!getSelectedModel(entry.config) &&
  isModelProvider({ category: entry.category }, entry.provider);

/** The (provider, model) pairs whose profiles are needed to size the entries. */
export function getModelProfileRequests(
  entries: ResourceEntry[],
): ModelProfileRequest[] {
  return entries.filter(isNewLocalModel).map((entry) => ({
    providerId: entry.provider.id,
    model: getSelectedModel(entry.config) as string,
  }));
}

/**
 * The profile the model is sized by: the one the provider recommends for the model
 * when it has a recommendation, otherwise the profile flagged `default`.
 */
function pickProfile(
  profiles: ModelDeployProfile[],
  recommendedProfileId: string | undefined,
): ModelDeployProfile | undefined {
  return (
    profiles.find((p) => p.id === recommendedProfileId) ??
    profiles.find((p) => p.default)
  );
}

const toResourceEntry = (resources: ResourcesLike): ProviderResourceEntry => ({
  cpu: resources.cpu || 0,
  memory: resources.memory || 0,
  storage: resources.storage || 0,
  accelerators: { ...(resources.accelerators || {}) },
});

/**
 * Adds the resources the entries will consume to `target`, de-duplicated by key.
 * - An existing instance consumes nothing: it is already deployed.
 * - A new local model consumes the resources of its profile (the recommended one,
 *   else the default one). They replace the provider-level resources.
 * - Everything else, and a model with no resolvable profile, uses the provider-level
 *   resources.
 */
export function addEntryResources(
  target: Record<string, ProviderResourceEntry>,
  entries: ResourceEntry[],
  getProfiles: GetModelProfiles,
): void {
  entries.forEach((entry) => {
    if (usesExistingInstance(entry.config)) return;

    let key = entry.fallbackKey;
    let resources = entry.provider.resources;

    if (isNewLocalModel(entry)) {
      const model = getSelectedModel(entry.config) as string;
      const recommended = entry.provider.recommendations?.find(
        (r) => r.model === model,
      )?.profile;
      const profile = pickProfile(
        getProfiles(entry.provider.id, model),
        recommended,
      );
      if (profile) {
        key = `${entry.componentType}-${entry.provider.id}-${model}-${profile.id}`;
        resources = profile.resources;
      }
    }

    if (resources && !target[key]) {
      target[key] = toResourceEntry(resources);
    }
  });
}
