import type { DeployOptionsLink, ModelOption } from "@/types/api.types";

export interface DropdownItem {
  id: string;
  label: string;
}

/** What the read-only view shows for a selected model instance. */
export interface ModelInstanceSummary {
  name: string;
  model: string;
  backend: string;
  deployment_type?: "local" | "remote";
}

/** The part of a deploy-options component the Model Management UI reads. */
export interface ModelComponentSource {
  category?: string;
  providers: Array<{
    id: string;
    models?: DeployOptionsLink;
    instances?: DeployOptionsLink;
  }>;
}

export interface ComponentConfig {
  providerId: string;
  params: Record<string, unknown>;
  /**
   * Model components only. "new" (default when absent) deploys a model with the
   * existing flow; "existing" uses an already-deployed instance (`instanceId`).
   */
  mode?: "new" | "existing";
  /** Id of the already-deployed model instance when `mode` is "existing". */
  instanceId?: string;
  /** Display data of the selected instance, for the collapsed card. */
  instance?: ModelInstanceSummary;
}

export interface ServiceConfig {
  enabled: boolean;
  version: string;
  components: Record<string, ComponentConfig>; // e.g., { llm: {...}, embedding: {...} }
  params: Record<string, unknown>; // Service-level params from schema
}

export type DeploymentRuntimeType = "podman" | "openshift" | "remote";

export interface DeployFormData {
  name: string;
  version: string;
  globalComponents: Record<string, ComponentConfig>; // e.g., { embedding: {...}, vector_store: {...} }
  services: Record<string, ServiceConfig>; // e.g., { digitize: {...}, chat: {...} }
  deploymentType: DeploymentRuntimeType;
  workerName: string;
  dataSources?: string[]; // selected data source connector IDs
  uploadFromSourceEnabled?: boolean; // toggle for "Upload data from source locations"
}

export interface BaseStepProps {
  title: string;
  formData: DeployFormData;
  onChange: (updates: Partial<DeployFormData>) => void;
  onEditingChange?: (isEditing: boolean) => void;
  onResourceStatusChange?: (hasInsufficientResources: boolean) => void;
  showNameError?: boolean;
  showWorkerError?: boolean;
  onWorkerErrorReset?: () => void;
  onComponentError?: (hasError: boolean) => void;
}

export interface ServiceConfigField {
  key: keyof ServiceConfig;
  label: string;
  /**
   * For isCustomComponent fields each entry also carries an optional providerId
   * so the backend dropdown can be filtered by the selected model (same pattern
   * as llmModelsWithProviders for LLM).
   */
  options: Array<{ id: string; text: string; providerId?: string }>;
  readonly?: boolean;
  globalValue?: string;
  /** Options are model names; provider is resolved via llmModelsWithProviders. */
  isModelFirst?: boolean;
  /**
   * Custom component type (e.g. custom_llm): model-first then backend, matching
   * the LLM pattern. options = flat model list across all providers with providerId.
   * providerOptions = full provider list for the backend dropdown.
   */
  isCustomComponent?: boolean;
  /** Provider options for the backend dropdown of a custom component. */
  providerOptions?: Array<{ id: string; text: string }>;
  /**
   * Custom component only: every model with the provider that offers it (not
   * de-duplicated), to find which backends support the selected model.
   */
  modelsWithProviders?: ModelOption[];
  /**
   * The deploy-options component behind a model field. Lets the card offer the
   * "register new / use existing instance" choice for Model Management providers.
   */
  deployComponent?: ModelComponentSource;
}

export interface ResourceItem {
  label: string;
  required: string;
  available: string;
  unit: string;
  type: "cpu" | "memory" | "accelerator" | "storage";
  acceleratorType?: string;
}

// Each flow's ACTION_TYPES object includes all of these plus its own unique keys.
// RESET_STATE is intentionally absent — each flow owns its own reset to preserve flow-specific fields.
export const SHARED_ACTION_TYPES = {
  SET_CURRENT_STEP: "SET_CURRENT_STEP",
  SET_IS_DEPLOYING: "SET_IS_DEPLOYING",
  SET_IS_EDITING: "SET_IS_EDITING",
  SET_HAS_INSUFFICIENT_RESOURCES: "SET_HAS_INSUFFICIENT_RESOURCES",
  SET_DEPLOY_ERROR: "SET_DEPLOY_ERROR",
  SET_FORM_DATA: "SET_FORM_DATA",
  UPDATE_FORM_DATA: "UPDATE_FORM_DATA",
  SET_SHOW_STEP_ONE_NAME_ERROR: "SET_SHOW_STEP_ONE_NAME_ERROR",
  SET_SHOW_STEP_ONE_WORKER_ERROR: "SET_SHOW_STEP_ONE_WORKER_ERROR",
  SHOW_DEPLOY_TOAST: "SHOW_DEPLOY_TOAST",
  HIDE_DEPLOY_TOAST: "HIDE_DEPLOY_TOAST",
} as const;

export type SharedDeployFlowAction =
  | { type: typeof SHARED_ACTION_TYPES.SET_CURRENT_STEP; payload: number }
  | { type: typeof SHARED_ACTION_TYPES.SET_IS_DEPLOYING; payload: boolean }
  | { type: typeof SHARED_ACTION_TYPES.SET_IS_EDITING; payload: boolean }
  | {
      type: typeof SHARED_ACTION_TYPES.SET_HAS_INSUFFICIENT_RESOURCES;
      payload: boolean;
    }
  | {
      type: typeof SHARED_ACTION_TYPES.SET_DEPLOY_ERROR;
      payload: string | null;
    }
  | { type: typeof SHARED_ACTION_TYPES.SET_FORM_DATA; payload: DeployFormData }
  | {
      type: typeof SHARED_ACTION_TYPES.UPDATE_FORM_DATA;
      payload: Partial<DeployFormData>;
    }
  | {
      type: typeof SHARED_ACTION_TYPES.SET_SHOW_STEP_ONE_NAME_ERROR;
      payload: boolean;
    }
  | {
      type: typeof SHARED_ACTION_TYPES.SET_SHOW_STEP_ONE_WORKER_ERROR;
      payload: boolean;
    }
  | { type: typeof SHARED_ACTION_TYPES.SHOW_DEPLOY_TOAST }
  | { type: typeof SHARED_ACTION_TYPES.HIDE_DEPLOY_TOAST };

export interface BaseDeployFlowProps {
  open: boolean;
  onClose: () => void;
  onSubmit: () => void;
}

export interface BaseDeployFlowState {
  currentStep: number;
  isDeploying: boolean;
  isEditing: boolean;
  hasInsufficientResources: boolean;
  deployError: string | null;
  deployToastOpen: boolean;
  formData: DeployFormData;
  showStepOneNameError: boolean;
  showStepOneWorkerError: boolean;
}
