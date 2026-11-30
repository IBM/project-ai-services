import { useCallback, useEffect, useRef, useState } from "react";
import { fetchModelProfiles } from "@/api/models.api";
import { dedupe } from "@/utils/requestManager";
import type { ModelDeployProfile } from "@/types/api.types";
import type {
  GetModelProfiles,
  ModelProfileRequest,
} from "../utils/modelResources";

interface UseModelProfilesResult {
  getProfiles: GetModelProfiles;
  /** True while a requested (provider, model) pair has no result yet. */
  profilesLoading: boolean;
}

const pairKey = (providerId: string, model: string) =>
  JSON.stringify([providerId, model]);

/**
 * Loads the hardware profiles (with resources) of the requested (provider, model)
 * pairs, so a deployment's resource requirements can be sized per model. A pair that
 * fails to load resolves to no profiles; callers then fall back to provider-level
 * resources. Results are kept for the lifetime of the component.
 */
export const useModelProfiles = (
  requests: ModelProfileRequest[],
  runtime: string,
): UseModelProfilesResult => {
  const [results, setResults] = useState<Record<string, ModelDeployProfile[]>>(
    {},
  );
  const requested = useRef(new Set<string>());
  const mounted = useRef(false);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const pairs = Array.from(
    new Set(requests.map((r) => pairKey(r.providerId, r.model))),
  ).sort();
  const requestKey = JSON.stringify([runtime, pairs]);

  useEffect(() => {
    const [rt, requestedPairs] = JSON.parse(requestKey) as [string, string[]];

    requestedPairs.forEach((pair) => {
      const resultKey = `${rt}|${pair}`;
      if (requested.current.has(resultKey)) return;
      requested.current.add(resultKey);

      const [providerId, model] = JSON.parse(pair) as [string, string];
      dedupe(`fetchModelProfiles:${resultKey}`, () =>
        fetchModelProfiles(model, providerId, rt),
      )
        .catch((): ModelDeployProfile[] => [])
        .then((profiles) => {
          if (!mounted.current) return;
          setResults((prev) => ({ ...prev, [resultKey]: profiles }));
        });
    });
  }, [requestKey]);

  const getProfiles = useCallback<GetModelProfiles>(
    (providerId, model) =>
      results[`${runtime}|${pairKey(providerId, model)}`] ?? [],
    [results, runtime],
  );

  const profilesLoading = pairs.some(
    (pair) => results[`${runtime}|${pair}`] === undefined,
  );

  return { getProfiles, profilesLoading };
};
