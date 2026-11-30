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
  /** True when loading the profiles of a requested (provider, model) pair failed. */
  profilesError: boolean;
}

const pairKey = (providerId: string, model: string) =>
  JSON.stringify([providerId, model]);

/**
 * Loads the hardware profiles (with resources) of the requested (provider, model)
 * pairs, so a deployment's resource requirements can be sized per model. Successful
 * results are kept for the lifetime of the component. A pair that fails to load is
 * not stored: callers fall back to provider-level resources and `profilesError` is
 * set. The pair is requested again the next time the requested pairs change.
 */
export const useModelProfiles = (
  requests: ModelProfileRequest[],
  runtime: string,
): UseModelProfilesResult => {
  const [results, setResults] = useState<Record<string, ModelDeployProfile[]>>(
    {},
  );
  const [failed, setFailed] = useState<Set<string>>(() => new Set());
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
      ).then(
        (profiles) => {
          if (!mounted.current) return;
          setResults((prev) => ({ ...prev, [resultKey]: profiles }));
          setFailed((prev) => {
            if (!prev.has(resultKey)) return prev;
            const next = new Set(prev);
            next.delete(resultKey);
            return next;
          });
        },
        () => {
          // Don't store the failure, so the pair can be requested again.
          requested.current.delete(resultKey);
          if (!mounted.current) return;
          setFailed((prev) => new Set(prev).add(resultKey));
        },
      );
    });
  }, [requestKey]);

  const getProfiles = useCallback<GetModelProfiles>(
    (providerId, model) =>
      results[`${runtime}|${pairKey(providerId, model)}`] ?? [],
    [results, runtime],
  );

  const profilesLoading = pairs.some((pair) => {
    const key = `${runtime}|${pair}`;
    return results[key] === undefined && !failed.has(key);
  });
  const profilesError = pairs.some((pair) => failed.has(`${runtime}|${pair}`));

  return { getProfiles, profilesLoading, profilesError };
};
