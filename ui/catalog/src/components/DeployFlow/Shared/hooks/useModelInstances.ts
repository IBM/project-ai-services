import { useEffect, useState } from "react";
import { fetchModelInstances } from "@/api/models.api";
import type { ModelInstanceFilters } from "../utils/modelComponent";
import type { ModelDeployment } from "@/types/api.types";

interface UseModelInstancesResult {
  instances: ModelDeployment[];
  totalItems: number;
  /** True while the current request is in flight (the previous rows stay in `instances`). */
  loading: boolean;
  /** True once any request has completed, so later loads dim the table, not skeleton it. */
  hasLoaded: boolean;
  error: string | null;
}

interface Result {
  key: string;
  instances: ModelDeployment[];
  totalItems: number;
  error: string | null;
}

/**
 * Loads one page of the already-deployed instances of a model component from the
 * deploy-options `instances.url`. Paging and search are done by the backend.
 * Stale responses (the inputs changed or the table unmounted) are discarded.
 */
export const useModelInstances = (
  instancesUrl: string,
  componentType: string,
  page: number,
  pageSize: number,
  search: string,
  filters: ModelInstanceFilters,
): UseModelInstancesResult => {
  const { providerIds, models } = filters;
  const filterKey = JSON.stringify([providerIds, models]);
  // The result is stored with the request it belongs to; "loading" is derived as
  // "no result for the current request yet", so no state is set from the effect start.
  const requestKey = `${instancesUrl}|${componentType}|${page}|${pageSize}|${search}|${filterKey}`;
  const [result, setResult] = useState<Result | null>(null);

  useEffect(() => {
    let cancelled = false;
    const controller = new AbortController();

    fetchModelInstances(
      instancesUrl,
      { componentType, page, pageSize, search, providerIds, models },
      { signal: controller.signal },
    )
      .then((response) => {
        if (cancelled) return;
        setResult({
          key: requestKey,
          instances: response.data,
          totalItems: response.pagination?.total_items ?? response.data.length,
          error: null,
        });
      })
      .catch((err) => {
        if (cancelled) return;
        setResult({
          key: requestKey,
          instances: [],
          totalItems: 0,
          error:
            err instanceof Error
              ? err.message
              : "Failed to load model instances",
        });
      });

    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [
    instancesUrl,
    componentType,
    page,
    pageSize,
    search,
    providerIds,
    models,
    requestKey,
  ]);

  const current = result?.key === requestKey ? result : null;
  return {
    // Keep the last rows on screen while the next page loads.
    instances: result?.instances ?? [],
    totalItems: result?.totalItems ?? 0,
    loading: current === null,
    hasLoaded: result !== null,
    error: current?.error ?? null,
  };
};
