import { useCallback, useEffect, useMemo, useReducer } from "react";
import {
  TextInput,
  Dropdown,
  Grid,
  Column,
  Toggletip,
  ToggletipButton,
  ToggletipContent,
  ClickableTile,
  IconButton,
} from "@carbon/react";
import { RadioButtonChecked, Information, Reset } from "@carbon/icons-react";
import { formatVersion } from "@/utils/string";
import styles from "../DeployFlow.shared.module.scss";
import type { DeployFormData, DeploymentRuntimeType } from "../types";
import type { WorkerApiResponse } from "@/types/api.types";
import {
  WORKER_RUNTIME_LABELS,
  LOCAL_WORKER_NAME,
  REMOTE_RUNTIME,
} from "@/constants";
import RegisterWorkerModal from "@/components/WorkerResourcesTable/RegisterWorkerModal";
import type { RegisterPhase } from "@/components/WorkerResourcesTable/types";
import { registerWorker } from "@/api/workerResources.api";

interface RegisterState {
  isOpen: boolean;
  phase: RegisterPhase;
  workerName: string;
  token: string;
  gatewayAddress: string;
  gatewayFingerprint: string;
  errorMessage: string;
}

type RegisterAction =
  | { type: "OPEN" }
  | { type: "CLOSE" }
  | { type: "SET_NAME"; payload: string }
  | { type: "SET_PHASE"; payload: RegisterPhase }
  | {
      type: "SUCCESS";
      payload: {
        token: string;
        gatewayAddress: string;
        gatewayFingerprint: string;
      };
    }
  | { type: "ERROR"; payload: string };

const REGISTER_INITIAL: RegisterState = {
  isOpen: false,
  phase: "idle",
  workerName: "",
  token: "",
  gatewayAddress: "",
  gatewayFingerprint: "",
  errorMessage: "",
};

function registerReducer(
  state: RegisterState,
  action: RegisterAction,
): RegisterState {
  switch (action.type) {
    case "OPEN":
      return { ...REGISTER_INITIAL, isOpen: true };
    case "CLOSE":
      return { ...state, isOpen: false };
    case "SET_NAME":
      return {
        ...state,
        workerName: action.payload,
        phase: state.phase === "invalid" ? "idle" : state.phase,
      };
    case "SET_PHASE":
      return { ...state, phase: action.payload };
    case "SUCCESS":
      return {
        ...state,
        phase: "success",
        token: action.payload.token,
        gatewayAddress: action.payload.gatewayAddress,
        gatewayFingerprint: action.payload.gatewayFingerprint,
      };
    case "ERROR":
      return { ...state, phase: "error", errorMessage: action.payload };
    default:
      return state;
  }
}

export interface StepOneComponentRow {
  type: string;
  name: string;
  hasModels: boolean; // true → model dropdown; false → provider dropdown
  modelOptions: Array<{ id: string; text: string }>;
  selectedModel: string;
  providerOptions: Array<{ id: string; text: string }>;
  selectedProviderId: string;
  description?: string;
}

export interface SharedStepOneProps {
  title: string;
  formData: DeployFormData;
  onChange: (updates: Partial<DeployFormData>) => void;
  // Version dropdown is hidden when version is omitted
  version?: string;
  versionLabel?: string;
  nameLabel?: string;
  nameInvalidText?: string;
  // Defaults to "not empty"
  isNameValid?: (name: string) => boolean;
  deploymentTypeHeading?: string;
  // Overrides the default worker-runtime tiles
  runtimeOptions?: Record<string, { label: string; description: string }>;
  // Runtime tiles shown grayed out and not selectable
  disabledRuntimes?: readonly string[];
  // Worker picker copy
  locationLabel?: string;
  locationTooltip?: string;
  showLocationHeading?: boolean;
  // Shown instead of the worker picker for remote
  remoteSection?: React.ReactNode;
  components?: StepOneComponentRow[];
  onComponentChange?: (componentType: string, providerId: string) => void;
  onModelChange?: (componentType: string, model: string) => void;
  showNameError?: boolean;
  showWorkerError?: boolean;
  onWorkerErrorReset?: () => void;
  workers: WorkerApiResponse[];
  isLoadingWorkers: boolean;
  refetchWorkers: () => void;
}

const DEFAULT_LOCATION_TOOLTIP =
  "A worker is a compute resource — such as a partition, virtual machine, or OpenShift cluster — that runs AI workloads on the platform. If the worker resource you need isn't listed, click the Register worker resource button to connect it to the platform.";

export const SharedStepOne = ({
  title,
  formData,
  onChange,
  version,
  versionLabel = "Version",
  nameLabel = "Name",
  nameInvalidText = "Name is required",
  isNameValid: isNameValidFn = (name) => !!name.trim(),
  deploymentTypeHeading = "Deployment type",
  runtimeOptions = WORKER_RUNTIME_LABELS,
  disabledRuntimes = [],
  locationLabel = "Worker resource",
  locationTooltip = DEFAULT_LOCATION_TOOLTIP,
  showLocationHeading = true,
  remoteSection,
  components = [],
  onComponentChange,
  onModelChange,
  showNameError = false,
  showWorkerError = false,
  onWorkerErrorReset,
  workers,
  isLoadingWorkers,
  refetchWorkers,
}: SharedStepOneProps) => {
  const isNameValid = isNameValidFn(formData.name);
  const versionOptions = version
    ? [{ id: version, text: formatVersion(version) }]
    : [];
  // Remote has no worker
  const showLocation = formData.deploymentType !== REMOTE_RUNTIME;

  const [registerState, dispatchRegister] = useReducer(
    registerReducer,
    REGISTER_INITIAL,
  );

  // Workers matching the selected runtime — Local is included when its runtime_type matches.
  // Only ready workers are shown; absent on --skip-local-worker installs.
  const filteredWorkers = useMemo(
    () =>
      workers.filter(
        (w) =>
          w.runtime_type === formData.deploymentType && w.status === "ready",
      ),
    [workers, formData.deploymentType],
  );

  // Local pinned first, then remaining remotes, then register sentinel.
  const workerOptions = useMemo(() => {
    const local = filteredWorkers.find((w) => w.name === LOCAL_WORKER_NAME);
    const remotes = filteredWorkers
      .filter((w) => w.name !== LOCAL_WORKER_NAME)
      .map((w) => ({ id: w.name, text: w.name }));
    const localOption = local ? [{ id: local.name, text: local.name }] : [];
    return [
      ...localOption,
      ...remotes,
      { id: "__register__", text: "Register worker resource" },
    ];
  }, [filteredWorkers]);

  // When the deployment type tile changes, reset workerName and clear any worker error.
  const handleDeploymentTypeChange = (value: string | number) => {
    const firstWorker = workers.find(
      (w) => w.runtime_type === value && w.status === "ready",
    );
    onChange({
      deploymentType: value as DeploymentRuntimeType,
      workerName: firstWorker?.name ?? "",
    });
    onWorkerErrorReset?.();
  };

  const handleWorkerDropdownChange = ({
    selectedItem,
  }: {
    selectedItem: { id: string; text: string } | null;
  }) => {
    if (!selectedItem) return;
    if (selectedItem.id === "__register__") {
      dispatchRegister({ type: "OPEN" });
      return;
    }
    onChange({ workerName: selectedItem.id });
  };

  const handleGenerateToken = useCallback(async () => {
    if (!registerState.workerName.trim()) {
      dispatchRegister({ type: "SET_PHASE", payload: "invalid" });
      return;
    }
    dispatchRegister({ type: "SET_PHASE", payload: "loading" });
    try {
      const result = await registerWorker(registerState.workerName.trim());
      dispatchRegister({
        type: "SUCCESS",
        payload: {
          token: result.token,
          gatewayAddress: result.gateway_address,
          gatewayFingerprint: result.gateway_fingerprint,
        },
      });
    } catch (err) {
      dispatchRegister({
        type: "ERROR",
        payload:
          err instanceof Error ? err.message : "Failed to register worker",
      });
    }
  }, [registerState.workerName]);

  // When modal closes after a successful registration, refresh the worker list.
  const handleModalClose = () => {
    const wasSuccess = registerState.phase === "success";
    dispatchRegister({ type: "CLOSE" });
    if (wasSuccess) refetchWorkers();
  };

  // When the worker list refreshes, sync formData if the selected worker is no longer present.
  // Guarded by isLoadingWorkers so we don't reset mid-fetch while workers is still [].
  // Also clears the worker error when a valid worker is auto-selected.
  useEffect(() => {
    if (isLoadingWorkers) return;
    const realOptions = workerOptions.filter((w) => w.id !== "__register__");
    const exists = realOptions.some((w) => w.id === formData.workerName);
    if (!exists) {
      const next = realOptions[0]?.id ?? "";
      if (formData.workerName !== next) {
        onChange({ workerName: next });
        if (next) onWorkerErrorReset?.();
      }
    }
  }, [
    workerOptions,
    formData.workerName,
    onChange,
    isLoadingWorkers,
    onWorkerErrorReset,
  ]);

  return (
    <>
      <div className={styles.stepHeader}>
        <h2 className={styles.stepTitle}>{title}</h2>
      </div>

      <div className={`${styles.formSection} ${styles.formSectionStepOne}`}>
        <Grid narrow className={styles.formGrid}>
          <Column sm={4} md={8} lg={16}>
            <div className={styles.formField}>
              <TextInput
                id="deploy-name"
                labelText={nameLabel}
                value={formData.name}
                invalid={showNameError && !isNameValid}
                invalidText={nameInvalidText}
                onChange={(e) => onChange({ name: e.target.value })}
              />
            </div>
          </Column>

          {version !== undefined && (
            <Column sm={4} md={8} lg={16}>
              <div className={styles.formField}>
                <Dropdown
                  id="deploy-version"
                  titleText={versionLabel}
                  label="Select version"
                  items={versionOptions}
                  itemToString={(item) => (item ? item.text : "")}
                  selectedItem={
                    versionOptions.find((v) => v.id === formData.version) ||
                    null
                  }
                  onChange={({ selectedItem }) =>
                    onChange({ version: selectedItem?.id || "" })
                  }
                />
              </div>
            </Column>
          )}

          {components.map((component) => {
            const labelNode = component.description ? (
              <div className={styles.labelWithInfo}>
                <span>{component.name}</span>
                <Toggletip align="top">
                  <ToggletipButton label="Additional information">
                    <Information />
                  </ToggletipButton>
                  <ToggletipContent>
                    <p>{component.description}</p>
                  </ToggletipContent>
                </Toggletip>
              </div>
            ) : (
              component.name
            );

            const dropdownProps = component.hasModels
              ? {
                  id: `${component.type}-model`,
                  items: component.modelOptions,
                  selectedItem:
                    component.modelOptions.find(
                      (m) => m.id === component.selectedModel,
                    ) || null,
                  onChange: ({
                    selectedItem,
                  }: {
                    selectedItem: { id: string; text: string } | null;
                  }) => onModelChange?.(component.type, selectedItem?.id || ""),
                }
              : {
                  id: `${component.type}-provider`,
                  items: component.providerOptions,
                  selectedItem:
                    component.providerOptions.find(
                      (p) => p.id === component.selectedProviderId,
                    ) || null,
                  onChange: ({
                    selectedItem,
                  }: {
                    selectedItem: { id: string; text: string } | null;
                  }) =>
                    onComponentChange?.(component.type, selectedItem?.id || ""),
                };

            return (
              <Column key={component.type} sm={4} md={8} lg={16}>
                <div className={styles.formField}>
                  <Dropdown
                    {...dropdownProps}
                    titleText={labelNode}
                    label={`Select ${component.name.toLowerCase()}`}
                    itemToString={(item) => (item ? item.text : "")}
                  />
                </div>
              </Column>
            );
          })}

          <Column sm={4} md={8} lg={16}>
            <p className={styles.deploymentSectionHeading}>
              {deploymentTypeHeading}
            </p>
            <div className={styles.deploymentTypeGrid}>
              {Object.entries(runtimeOptions).map(
                ([value, { label, description }]) => {
                  const isSelected = formData.deploymentType === value;
                  const isDisabled = disabledRuntimes.includes(value);
                  return (
                    <ClickableTile
                      key={value}
                      id={`deployment-type-${value}`}
                      disabled={isDisabled}
                      className={`${styles.deploymentTypeTile} ${
                        isSelected ? styles.deploymentTypeTileSelected : ""
                      } ${isDisabled ? styles.deploymentTypeTileDisabled : ""}`}
                      onClick={() => handleDeploymentTypeChange(value)}
                    >
                      {isSelected && (
                        <div className={styles.deploymentTypeTileCheck}>
                          <RadioButtonChecked size={16} />
                        </div>
                      )}
                      <div className={styles.deploymentTypeTileContent}>
                        <p className={styles.deploymentTileLabel}>{label}</p>
                        <p className={styles.deploymentTileDescription}>
                          {description}
                        </p>
                      </div>
                    </ClickableTile>
                  );
                },
              )}
            </div>
          </Column>

          {showLocation && (
            <Column sm={4} md={8} lg={16}>
              <div className={styles.deploymentLocationField}>
                {showLocationHeading && (
                  <p className={styles.deploymentSectionHeading}>
                    Deployment location
                  </p>
                )}
                <div className={styles.deploymentLocationLabel}>
                  <span>{locationLabel}</span>
                  <Toggletip align="top-start">
                    <ToggletipButton label={`${locationLabel} information`}>
                      <Information />
                    </ToggletipButton>
                    <ToggletipContent>
                      <p>{locationTooltip}</p>
                    </ToggletipContent>
                  </Toggletip>
                </div>
                <div className={styles.deploymentLocationRow}>
                  <div className={styles.workerDropdownWrapper}>
                    <Dropdown
                      id="deploy-location"
                      titleText=""
                      hideLabel
                      label="Choose an option"
                      items={workerOptions}
                      itemToString={(item) => (item ? item.text : "")}
                      disabled={isLoadingWorkers}
                      invalid={showWorkerError && !formData.workerName}
                      invalidText="Worker resource is required"
                      selectedItem={
                        workerOptions.find(
                          (w) => w.id === formData.workerName,
                        ) || null
                      }
                      onChange={handleWorkerDropdownChange}
                    />
                  </div>
                  <IconButton
                    label="Refresh worker list"
                    kind="tertiary"
                    size="md"
                    className={styles.refreshButton}
                    onClick={refetchWorkers}
                  >
                    <Reset />
                  </IconButton>
                </div>
              </div>
            </Column>
          )}

          {!showLocation && remoteSection && (
            <Column sm={4} md={8} lg={16}>
              {remoteSection}
            </Column>
          )}
        </Grid>
      </div>

      <RegisterWorkerModal
        isOpen={registerState.isOpen}
        phase={registerState.phase}
        workerName={registerState.workerName}
        token={registerState.token}
        gatewayAddress={registerState.gatewayAddress}
        gatewayFingerprint={registerState.gatewayFingerprint}
        errorMessage={registerState.errorMessage}
        onWorkerNameChange={(value) =>
          dispatchRegister({ type: "SET_NAME", payload: value })
        }
        onGenerateToken={() => void handleGenerateToken()}
        onClose={handleModalClose}
      />
    </>
  );
};
