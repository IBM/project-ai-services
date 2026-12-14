export const APP_NAME = "IBM Power AI Launchpad";

export const GENERIC_ERROR_MESSAGE =
  "An unexpected error occurred. Please try again.";

export const COMPONENT_TYPES = {
  LLM: "llm",
  RERANKER: "reranker",
  EMBEDDING: "embedding",
  VECTOR_STORE: "vector_store",
} as const;

export type ComponentType =
  (typeof COMPONENT_TYPES)[keyof typeof COMPONENT_TYPES];

// `category` that deploy-options gives to components served by Model Management.
export const MODEL_COMPONENT_CATEGORY = "models" as const;

export const DEPLOYMENT_STATUS = {
  INITIALIZING: "Initializing",
  DOWNLOADING: "Downloading",
  DEPLOYING: "Deploying",
  RUNNING: "Running",
  DELETING: "Deleting",
  STOPPED: "Stopped",
  ERROR: "Error",
  CONNECTED: "connected",
  OFFLINE: "offline",
} as const;

export type DeploymentStatus =
  (typeof DEPLOYMENT_STATUS)[keyof typeof DEPLOYMENT_STATUS];

// The worker name used by the local (same-node) deployment target.
export const LOCAL_WORKER_NAME = "Local";

// The default runtime used when no worker runtime is known yet.
export const DEFAULT_RUNTIME = "podman" as const;

// Runtime id for models served from an external endpoint rather than a worker.
export const REMOTE_RUNTIME = "remote" as const;

// Runtimes that run on a worker; unavailable to remote-only models.
export const LOCAL_RUNTIMES: readonly string[] = ["podman", "openshift"];

// Provider deployment types as returned by the models API.
export const PROVIDER_DEPLOYMENT_TYPES = {
  LOCAL: "local",
  REMOTE: "remote",
} as const;

export const WORKER_RUNTIME_LABELS: Record<
  string,
  { short: string; label: string; description: string }
> = {
  podman: {
    short: "RHEL",
    label: "Red Hat Enterprise Linux (RHEL)",
    description:
      "Deploys services as standalone containers directly on a RHEL host using Podman. Ideal for lightweight, single-host deployments.",
  },
  openshift: {
    short: "OCP",
    label: "Red Hat OpenShift (OCP)",
    description:
      "Deploys services as managed workloads on a Red Hat OpenShift cluster. Ideal for Kubernetes-orchestrated, large-scale deployments.",
  },
} as const;

// TODO: Make provider tag labels customizable and receive tag metadata from the backend API.
export const PROVIDER_TAG_LABELS: Record<string, string> = {
  "vllm-spyre": "IBM Spyre",
  "vllm-cpu": "CPU",
  watsonx: "Remote",
  "vllm-rocm": "AMD GPU",
  hosted_vllm: "Remote",
};
