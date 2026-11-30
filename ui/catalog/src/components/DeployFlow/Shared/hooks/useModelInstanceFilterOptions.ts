import { useEffect, useState } from "react";
import { fetchModelInstances } from "@/api/models.api";
import type { FilterOption } from "@/components/FilterPanel";

interface FilterOptions {
  backendOptions: FilterOption[];
  modelOptions: FilterOption[];
}

const EMPTY: FilterOptions = { backendOptions: [], modelOptions: [] };
const PAGE_SIZE = 100;

/**
 * Distinct backends and models of all deployed instances of a component type, for the
 * filter panel. Like the Models page, the options come from the unfiltered list.
 * Failures keep the options empty: they are non-critical.
 */
export const useModelInstanceFilterOptions = (
  instancesUrl: string,
  componentType: string,
): FilterOptions => {
  const [options, setOptions] = useState<FilterOptions>(EMPTY);

  useEffect(() => {
    const controller = new AbortController();

    const load = async () => {
      const backends = new Map<string, string>();
      const models = new Set<string>();
      let page = 1;
      let hasNext = true;

      while (hasNext) {
        const { data, pagination } = await fetchModelInstances(
          instancesUrl,
          { componentType, page, pageSize: PAGE_SIZE },
          { signal: controller.signal },
        );
        data.forEach((instance) => {
          if (instance.provider) {
            backends.set(instance.provider.id, instance.provider.name);
          }
          models.add(instance.model);
        });
        hasNext = pagination?.has_next ?? false;
        page++;
      }

      if (controller.signal.aborted) return;
      setOptions({
        backendOptions: [...backends].map(([id, name]) => ({
          id,
          label: name,
        })),
        modelOptions: [...models].map((name) => ({ id: name })),
      });
    };

    load().catch(() => {
      // Filter options are non-critical; keep the previous (empty) lists.
    });

    return () => controller.abort();
  }, [instancesUrl, componentType]);

  return options;
};
