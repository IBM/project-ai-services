import type {
  DeployOptionsResponse,
  ModelOption,
  ProviderSchema,
  WorkerApiResponse,
} from "@/types/api.types";

import { SHARED_ACTION_TYPES } from "../Shared/types";
import type { BaseStepProps, SharedDeployFlowAction } from "../Shared/types";

export const ACTION_TYPES = {
  ...SHARED_ACTION_TYPES,
  RESET_STATE: "RESET_STATE",
} as const;

export type DeployFlowAction =
  SharedDeployFlowAction | { type: typeof ACTION_TYPES.RESET_STATE };

export interface StepProps extends BaseStepProps {
  deployOptions: DeployOptionsResponse;
  providerParamsByType: Record<string, Record<string, ProviderSchema>>;
  /** Models of Model Management providers, by component type and provider id. */
  providerModelsByType: Record<string, Record<string, ModelOption[]>>;
  runtime?: string;
  workers: WorkerApiResponse[];
  isLoadingWorkers: boolean;
  refetchWorkers: () => void;
}
