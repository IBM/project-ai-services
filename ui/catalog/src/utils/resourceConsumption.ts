import type {
  AcceleratorCards,
  ResourceAllocation,
  UsedResourcesResponse,
} from "@/types/api.types";

// Converts bytes to GB with one decimal place
const bytesToGbOneDecimal = (bytes: number) =>
  Math.round((bytes / 1024 ** 3) * 10) / 10;

// Maps a resources API response to the processor and memory rows and the accelerator card list shown in the UI
export function transformResourceConsumption(response: UsedResourcesResponse): {
  resources: ResourceAllocation[];
  acceleratorCards: AcceleratorCards[];
} {
  return {
    resources: [
      {
        name: "Processors",
        used: response.cpu?.used_cpu ?? 0,
        allocated: response.cpu?.total_cpu ?? 0,
        unit: "vCPUs",
      },
      {
        name: "Memory",
        used: bytesToGbOneDecimal(response.memory?.used_bytes ?? 0),
        allocated: bytesToGbOneDecimal(response.memory?.total_bytes ?? 0),
        unit: "GB",
      },
    ],
    acceleratorCards: Object.values(response.accelerators ?? {})
      .flat()
      .map((cardId) => ({ id: cardId, label: cardId })),
  };
}

// Returns used/allocated as a whole percentage; 0 when nothing is allocated
export function calculatePercentage(used: number, allocated: number): number {
  if (allocated === 0) return 0;
  return Math.round((used / allocated) * 100);
}
