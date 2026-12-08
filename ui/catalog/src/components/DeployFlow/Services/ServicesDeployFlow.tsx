import {
  useReducer,
  useEffect,
  useRef,
  useMemo,
  useState,
  useCallback,
} from "react";
import { useWorkers } from "@/hooks/useWorkers";
import type {
  ServicesDeployFlowProps,
  DeployFlowState,
  DeployFlowAction,
} from "./types.ts";
import { ACTION_TYPES } from "./types.ts";
import {
  sharedDeployFlowReducer,
  useDeployFlowReducer,
} from "../Shared/hooks/useDeployFlowReducer";
import { getRequiredFieldKeys } from "../Shared/utils/paramFilter";
import {
  getDatasourceFields,
  omitDatasourceParams,
} from "@/utils/schemaParser";
import { usesExistingInstance } from "../Shared/utils/modelComponent";
import { deployApplication } from "@/api/applications.api";
import { transformToDeploymentPayload } from "./utils/serviceDeploymentTransform";
import { runDeployment } from "../Shared/utils/runDeployment";
import { DeployTearsheetShell } from "../Shared/components/DeployTearsheetShell";
import { StepOne } from "./steps/ServicesStepOne";
import { ServicesStepTwo as StepTwo } from "./steps/ServicesStepTwo";
import { StepZero } from "./steps/StepZero";
import { SharedDatasourceStep } from "../Shared/steps/SharedDatasourceStep";
import { ServiceDatasourceStep } from "../Shared/steps/ServiceDatasourceStep";
import { useServiceDeployOptions } from "./hooks/useServiceDeployOptions";
import { useServiceDeployStore } from "@/store/serviceDeploy.store";
import { initializeFormData } from "./utils/formDataInitializer";
import {
  BASE_INITIAL_STATE,
  DEFAULT_FORM_DATA,
} from "../Shared/utils/formData";

const BASE_STEPS = [
  {
    label: "Select service",
    description: "Choose a service to deploy",
  },
  {
    label: "Provide service details",
    description: "Configure basic settings",
  },
  {
    label: "Configure service",
    description: "Select and configure service",
  },
];

const DATASOURCE_STEP = {
  label: "Select data connectors",
  description: "Connect data connectors to your service",
};

// Used when the service marks its data connector mandatory (datasource.required)
const REQUIRED_DATASOURCE_STEP = {
  label: "Connect data connectors",
  description: "Connect the data connector your service needs",
};

const STEP_ONE = 1;

const getInitialState = (): DeployFlowState => ({
  ...BASE_INITIAL_STATE,
  formData: {
    name: "Service deployment (copy)",
    version: "",
    globalComponents: {},
    services: {},
    ...DEFAULT_FORM_DATA,
    dataSources: [],
    uploadFromSourceEnabled: false,
  },
  selectedServiceId: null,
  currentStep: 0,
  hasDatasourceStepError: false,
  showDatasourceSelectionError: false,
});

const servicesDeployFlowReducer = (
  state: DeployFlowState,
  action: DeployFlowAction,
): DeployFlowState => {
  switch (action.type) {
    case ACTION_TYPES.SET_SELECTED_SERVICE:
      return { ...state, selectedServiceId: action.payload };
    case ACTION_TYPES.SET_DATASOURCE_STEP_ERROR:
      return { ...state, hasDatasourceStepError: action.payload };
    case ACTION_TYPES.SET_SHOW_DATASOURCE_SELECTION_ERROR:
      return { ...state, showDatasourceSelectionError: action.payload };
    case ACTION_TYPES.RESET_STATE:
      return getInitialState();
    default:
      return sharedDeployFlowReducer(state, action);
  }
};

export const ServicesDeployFlow = ({
  open,
  onClose,
  onSubmit,
  preSelectedServiceId,
}: ServicesDeployFlowProps) => {
  const [hasStep2SchemaError, setHasStep2SchemaError] = useState(false);

  const {
    workers,
    isLoading: isLoadingWorkers,
    refetch: refetchWorkers,
  } = useWorkers();

  const [state, dispatch] = useReducer(servicesDeployFlowReducer, {
    ...getInitialState(),
    selectedServiceId: preSelectedServiceId ?? null,
    currentStep: preSelectedServiceId ? STEP_ONE : 0,
  });

  // Track if form data has been initialized for the current service to prevent re-initialization
  const hasInitializedFormData = useRef<string | null>(null);

  const runtime = state.formData.deploymentType;

  // Only fetch deploy options when on step 1 or later (after user clicks Next)
  const shouldFetchDeployOptions =
    state.currentStep >= STEP_ONE && state.selectedServiceId;
  const { deployOptions, serviceSchema, serviceSchemaError, isLoading, error } =
    useServiceDeployOptions(
      shouldFetchDeployOptions ? state.selectedServiceId : null,
      open,
      runtime,
    );

  // Derive the dynamic step list once deploy options are loaded.
  // Must be declared after deployOptions to avoid a TDZ ReferenceError.
  const hasDatasourceStep = useMemo(
    () => deployOptions?.accepts_datasource === true,
    [deployOptions],
  );

  const datasourceRequired = deployOptions?.datasource?.required === true;

  // Schema fields flagged x-ui-datasource-param move to the data-source step
  // (only for services that declare a datasource block).
  const hasDatasourceFields = useMemo(
    () => hasDatasourceStep && getDatasourceFields(serviceSchema).length > 0,
    [hasDatasourceStep, serviceSchema],
  );
  // A mandatory data connector, or schema-driven data-connector fields, replace the optional upload toggle step
  const usesServiceDatasourceStep =
    hasDatasourceStep && (datasourceRequired || hasDatasourceFields);
  const configureSchema = useMemo(
    () =>
      hasDatasourceStep ? omitDatasourceParams(serviceSchema) : serviceSchema,
    [hasDatasourceStep, serviceSchema],
  );

  const steps = useMemo(() => {
    if (!hasDatasourceStep) return BASE_STEPS;
    return [
      ...BASE_STEPS,
      datasourceRequired ? REQUIRED_DATASOURCE_STEP : DATASOURCE_STEP,
    ];
  }, [hasDatasourceStep, datasourceRequired]);

  const LAST_STEP = steps.length - 1;

  // Get services from store to access service description
  const services = useServiceDeployStore((state) => state.services);

  // Find the selected service to get its description
  const selectedService = services?.find(
    (service) => service.id === state.selectedServiceId,
  );

  useEffect(() => {
    if (open && preSelectedServiceId) {
      dispatch({
        type: ACTION_TYPES.SET_SELECTED_SERVICE,
        payload: preSelectedServiceId,
      });
      dispatch({ type: ACTION_TYPES.SET_CURRENT_STEP, payload: STEP_ONE });
    } else if (!open) {
      hasInitializedFormData.current = null;
      dispatch({ type: ACTION_TYPES.RESET_STATE });
    }
  }, [open, preSelectedServiceId]);

  // Initialize form data dynamically when deploy options are loaded (only once per service).
  // When a service declares a schema URL, wait for the schema to arrive before initializing
  // so field defaults can be seeded correctly.
  useEffect(() => {
    if (
      open &&
      state.currentStep >= STEP_ONE &&
      deployOptions &&
      state.selectedServiceId &&
      hasInitializedFormData.current !== state.selectedServiceId
    ) {
      // Guard: if schema URL is declared but schema hasn't arrived yet, wait.
      // If the schema fetch errored, unblock so the error can be surfaced.
      if (deployOptions.schema && !serviceSchema && !serviceSchemaError) return;

      hasInitializedFormData.current = state.selectedServiceId;

      // Initialize form data dynamically from API response
      const formData = initializeFormData(
        deployOptions,
        state.selectedServiceId,
        undefined,
        serviceSchema,
      );

      dispatch({
        type: ACTION_TYPES.SET_FORM_DATA,
        payload: formData,
      });
    }
  }, [
    open,
    state.currentStep,
    deployOptions,
    state.selectedServiceId,
    serviceSchema,
    serviceSchemaError,
  ]);

  const providerSchemas = useServiceDeployStore(
    (state) => state.providerSchemas,
  );

  // Helper function to check if all required fields are filled for the selected service.
  // Covers component provider credential fields (LLM, embedding, vector store,
  // reranker, custom) and service-level schema required fields.
  const areAllRequiredFieldsFilled = useMemo(() => {
    if (
      !state.selectedServiceId ||
      !state.formData.services[state.selectedServiceId]
    ) {
      return true; // If no service selected, allow proceeding
    }

    const serviceConfig = state.formData.services[state.selectedServiceId];

    // --- 1. Component provider required credential fields ---
    // Covers LLM, embedding, vector store, reranker, and all custom component types.
    // These all use the isCustomComponent path in the service card, so their
    // credentials live in componentConfig.params (not serviceConfig.params).
    if (deployOptions) {
      for (const component of deployOptions.components) {
        const componentConfig = serviceConfig?.components?.[component.type];
        if (!componentConfig?.providerId) continue;
        // An existing instance hides the credential inputs and needs none.
        if (usesExistingInstance(componentConfig)) continue;

        const schemaKey = `${state.selectedServiceId}:${component.type}:${componentConfig.providerId}:${runtime}`;
        const providerSchema = providerSchemas[schemaKey];

        if (!providerSchema?.required) continue;

        const allFilled = providerSchema.required
          .filter((fieldKey) => fieldKey !== "model")
          .every((fieldKey) => {
            const value = componentConfig.params?.[fieldKey];
            return (
              value !== undefined &&
              value !== null &&
              String(value).trim() !== ""
            );
          });
        if (!allFilled) return false;
      }
    }

    // --- 2. Service-level schema required fields ---
    if (configureSchema) {
      const requiredFields = getRequiredFieldKeys(configureSchema);
      if (requiredFields.length > 0) {
        const params = serviceConfig.params || {};
        const allFilled = requiredFields.every((fieldKey) => {
          const value = params[fieldKey];
          // A required checkbox (e.g. accepting terms) must be ticked
          return (
            value !== undefined &&
            value !== null &&
            value !== false &&
            String(value).trim() !== ""
          );
        });
        if (!allFilled) return false;
      }
    }

    return true;
  }, [
    state.selectedServiceId,
    state.formData.services,
    providerSchemas,
    configureSchema,
    deployOptions,
    runtime,
  ]);

  const {
    handleNext,
    handleFormDataChange,
    handleEditingChange,
    handleResourceStatusChange,
    handleBack,
  } = useDeployFlowReducer(dispatch, state.currentStep, STEP_ONE, LAST_STEP);

  const handleServiceSelect = (serviceId: string) => {
    dispatch({ type: ACTION_TYPES.SET_SELECTED_SERVICE, payload: serviceId });
  };

  const handleSubmit = async () => {
    if (!deployOptions) {
      dispatch({
        type: ACTION_TYPES.SET_DEPLOY_ERROR,
        payload: "Deploy options not loaded",
      });
      dispatch({ type: ACTION_TYPES.SHOW_DEPLOY_TOAST });
      return;
    }

    // If toggle is on but no data connectors selected, show inline error and bail.
    const uploadEnabled = state.formData.uploadFromSourceEnabled ?? false;
    const hasDataSources = (state.formData.dataSources ?? []).length > 0;
    if (hasDatasourceStep && uploadEnabled && !hasDataSources) {
      dispatch({
        type: ACTION_TYPES.SET_SHOW_DATASOURCE_SELECTION_ERROR,
        payload: true,
      });
      return;
    }

    await runDeployment({
      dispatch,
      deploy: async () => {
        const runtimeSuffix = `:${runtime}`;
        const resolvedSchemas = Object.fromEntries(
          Object.entries(providerSchemas)
            .filter(([key]) => key.endsWith(runtimeSuffix))
            .map(([key, schema]) => [
              key.slice(0, key.length - runtimeSuffix.length),
              schema,
            ]),
        );
        const deploymentPayload = await transformToDeploymentPayload(
          state.formData,
          deployOptions,
          resolvedSchemas,
          serviceSchema,
        );
        await deployApplication(deploymentPayload);
      },
      onSuccess: () => {
        onSubmit();
        dispatch({ type: ACTION_TYPES.RESET_STATE });
        onClose();
      },
    });
  };

  const handleClose = () => {
    dispatch({ type: ACTION_TYPES.RESET_STATE });
    hasInitializedFormData.current = null;
    setHasStep2SchemaError(false);
    onClose();
  };

  const isLastStep = state.currentStep === LAST_STEP;

  const onLoadingStep = state.currentStep > 0;
  const shellIsLoading =
    onLoadingStep &&
    ((!deployOptions && isLoading) ||
      (deployOptions?.schema != null &&
        !serviceSchema &&
        !serviceSchemaError &&
        isLoading));
  const shellError = onLoadingStep ? (error ?? serviceSchemaError) : null;
  // The configure step is always the step just before the optional datasource step.
  const CONFIGURE_STEP = hasDatasourceStep ? LAST_STEP - 1 : LAST_STEP;

  const isPrimaryDisabled =
    (state.currentStep === 0 && !state.selectedServiceId) ||
    shellIsLoading ||
    !!shellError ||
    (state.currentStep === CONFIGURE_STEP &&
      (hasStep2SchemaError ||
        state.isEditing ||
        !areAllRequiredFieldsFilled)) ||
    (isLastStep && hasDatasourceStep && state.hasDatasourceStepError);

  const stepsWithCompletion = [
    { ...steps[0], complete: !!state.selectedServiceId },
    ...steps.slice(1),
  ];

  const handleWorkerErrorReset = useCallback(
    () =>
      dispatch({
        type: ACTION_TYPES.SET_SHOW_STEP_ONE_WORKER_ERROR,
        payload: false,
      }),
    [dispatch],
  );

  const handleDatasourceStepError = useCallback(
    (hasError: boolean) =>
      dispatch({
        type: ACTION_TYPES.SET_DATASOURCE_STEP_ERROR,
        payload: hasError,
      }),
    [dispatch],
  );

  return (
    <DeployTearsheetShell
      open={open}
      onClose={handleClose}
      title="Deploy service"
      steps={stepsWithCompletion}
      currentStep={state.currentStep}
      isLastStep={isLastStep}
      isDeploying={state.isDeploying}
      isPrimaryDisabled={isPrimaryDisabled}
      onBack={handleBack}
      onNext={() => handleNext(state.formData.name, state.formData.workerName)}
      onSubmit={handleSubmit}
      deployError={state.deployError}
      deployToastOpen={state.deployToastOpen}
      onRetryDeploy={handleSubmit}
      onDismissToast={() => dispatch({ type: ACTION_TYPES.HIDE_DEPLOY_TOAST })}
      isLoading={shellIsLoading}
      error={shellError}
    >
      {state.currentStep === 0 && (
        <StepZero
          title="Select service"
          selectedServiceId={state.selectedServiceId}
          onServiceSelect={handleServiceSelect}
          isOpen={open}
        />
      )}
      {state.currentStep === STEP_ONE && deployOptions && (
        <StepOne
          title="Provide service details"
          formData={state.formData}
          onChange={handleFormDataChange}
          deployOptions={deployOptions}
          selectedServiceId={state.selectedServiceId}
          showNameError={state.showStepOneNameError}
          showWorkerError={state.showStepOneWorkerError}
          onWorkerErrorReset={handleWorkerErrorReset}
          runtime={runtime}
          workers={workers}
          isLoadingWorkers={isLoadingWorkers}
          refetchWorkers={refetchWorkers}
        />
      )}
      {state.currentStep === CONFIGURE_STEP && deployOptions && (
        <StepTwo
          title="Configure services"
          formData={state.formData}
          onChange={handleFormDataChange}
          deployOptions={deployOptions}
          onEditingChange={handleEditingChange}
          onResourceStatusChange={handleResourceStatusChange}
          selectedServiceId={state.selectedServiceId}
          serviceDescription={selectedService?.description}
          isLoadingOptions={!!isLoading}
          onComponentError={setHasStep2SchemaError}
          runtime={runtime}
          serviceSchema={configureSchema}
        />
      )}
      {isLastStep && usesServiceDatasourceStep && deployOptions && (
        <ServiceDatasourceStep
          title={steps[LAST_STEP].label}
          formData={state.formData}
          onChange={handleFormDataChange}
          onComponentError={handleDatasourceStepError}
          deployOptions={deployOptions}
          serviceId={state.selectedServiceId ?? ""}
          serviceSchema={serviceSchema}
        />
      )}
      {isLastStep && hasDatasourceStep && !usesServiceDatasourceStep && (
        <SharedDatasourceStep
          title="Select data connectors"
          formData={state.formData}
          onChange={(updates) => {
            // Clear the selection error as soon as the user interacts
            // (toggles off, or picks a source).
            if (
              updates.uploadFromSourceEnabled === false ||
              (updates.dataSources && updates.dataSources.length > 0)
            ) {
              dispatch({
                type: ACTION_TYPES.SET_SHOW_DATASOURCE_SELECTION_ERROR,
                payload: false,
              });
            }
            handleFormDataChange(updates);
          }}
          onComponentError={handleDatasourceStepError}
          showSelectionError={state.showDatasourceSelectionError}
          serviceType={state.selectedServiceId ?? undefined}
        />
      )}
    </DeployTearsheetShell>
  );
};
