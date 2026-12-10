import { useEffect, useState } from "react";
import { fetchApplicationResources } from "@/api/applications.api";
import { fetchModelResources } from "@/api/models.api";
import { transformResourceConsumption } from "@/utils/resourceConsumption";
import type { AcceleratorCards, ResourceAllocation } from "@/types/api.types";

export type ResourceOwnerKind = "application" | "model";

interface ResourceConsumptionState {
  key: string;
  resources: ResourceAllocation[];
  acceleratorCards: AcceleratorCards[];
  error: string | null;
}

// Loads CPU, memory and accelerator consumption of an application or a model
export const useResourceConsumption = (kind: ResourceOwnerKind, id: string) => {
  const key = `${kind}:${id}`;
  // State is tagged with the key it was loaded for, so data from a previous resource is never returned
  const [state, setState] = useState<ResourceConsumptionState | null>(null);

  useEffect(() => {
    if (!id) return;

    const controller = new AbortController();
    const fetcher =
      kind === "model" ? fetchModelResources : fetchApplicationResources;

    fetcher(id, { signal: controller.signal })
      .then((data) => {
        if (controller.signal.aborted) return;
        setState({ key, ...transformResourceConsumption(data), error: null });
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        setState({
          key,
          resources: [],
          acceleratorCards: [],
          error:
            err instanceof Error ? err.message : "Failed to load resources",
        });
      });

    return () => controller.abort();
  }, [kind, id, key]);

  const current = state?.key === key ? state : null;

  return {
    resources: current?.resources ?? [],
    acceleratorCards: current?.acceleratorCards ?? [],
    error: current?.error ?? null,
    isLoading: !id ? false : current === null,
  };
};
