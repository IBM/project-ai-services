import { Fragment, useMemo, useState } from "react";
import { Button, Dropdown, TextInput } from "@carbon/react";
import { ProductiveCard } from "@carbon/ibm-products";
import { Edit, View, ViewOff } from "@carbon/icons-react";
import styles from "../DeployFlow.shared.module.scss";
import type {
  ComponentConfig,
  ServiceConfig,
  ServiceConfigField,
} from "../types";
import { ModelInstanceSelector } from "./ModelInstanceSelector/ModelInstanceSelector";
import {
  getInstancesUrl,
  hasMissingInstance,
  usesExistingInstance,
  withInstanceSelection,
  withModelMode,
} from "../utils/modelComponent";
import { getDisplayName } from "../utils/displayHelpers";
import { DynamicSchemaFields } from "./DynamicSchemaFields";
import type {
  DeployOptionsComponent as Component,
  ProviderSchema,
  JSONSchema,
  ModelOption,
} from "@/types/api.types";
import { parseSchema, validateField } from "@/utils/schemaParser";
import { shouldShowParam } from "../utils/paramFilter";
import { COMPONENT_TYPES, type ComponentType } from "@/constants";

export interface ServiceConfigCardProps {
  serviceId: string;
  serviceName: string;
  config: ServiceConfig;
  description: string;
  fields: ServiceConfigField[];
  isEditing: boolean;
  currentConfig: ServiceConfig | null;
  providerParamsByType: Record<string, Record<string, ProviderSchema>>;
  /** The LLM or reranker component for this service. Null when the service has neither. */
  inferenceComponent: Component | null;
  /** Service-level schema passed from the parent — no store access inside this component. */
  serviceSchema: JSONSchema | null;
  /**
   * Model→provider mapping used to auto-select a compatible inference backend
   * when the user picks a model.
   */
  llmModelsWithProviders: ModelOption[];
  onEdit: () => void;
  onApply: () => void;
  onCancel: () => void;
  onUpdateConfig: (updates: Partial<ServiceConfig>) => void;
}

export const ServiceConfigCard: React.FC<ServiceConfigCardProps> = ({
  serviceId,
  serviceName,
  config,
  description,
  fields,
  isEditing,
  currentConfig,
  providerParamsByType,
  inferenceComponent,
  serviceSchema,
  llmModelsWithProviders,
  onEdit,
  onApply,
  onCancel,
  onUpdateConfig,
}) => {
  // Which component type is the inference component for this service.
  // Null when the service has no LLM or reranker.
  const inferenceComponentType: ComponentType | null = inferenceComponent
    ? (inferenceComponent.type as ComponentType)
    : null;

  const [showPasswords, setShowPasswords] = useState<Record<string, boolean>>(
    {},
  );
  const [hasValidationError, setHasValidationError] = useState(false);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [showInstanceError, setShowInstanceError] = useState(false);

  // Components using an already-deployed model instance have no params to validate
  // and no backend or credentials to show.
  const isExistingInstance = (componentType: string) =>
    usesExistingInstance(currentConfig?.components?.[componentType]);

  // Parse service-level schema fields
  const serviceFields = useMemo(() => {
    if (!serviceSchema) return [];
    return parseSchema(serviceSchema);
  }, [serviceSchema]);

  const togglePasswordVisibility = (key: string) => {
    setShowPasswords((prev) => ({
      ...prev,
      [key]: !prev[key],
    }));
  };

  const buildFieldErrors = (): Record<string, string> => {
    if (!currentConfig?.params) {
      return {};
    }

    const errors: Record<string, string> = {};

    // Validate provider credential fields when an inference component is selected.
    const currentInferenceProviderId = inferenceComponentType
      ? currentConfig.components?.[inferenceComponentType]?.providerId
      : undefined;
    if (
      currentInferenceProviderId &&
      inferenceComponentType &&
      !isExistingInstance(inferenceComponentType)
    ) {
      const paramsMap = providerParamsByType[inferenceComponentType] || {};
      const providerSchema = paramsMap[currentInferenceProviderId];

      if (providerSchema?.properties) {
        const providerFields = parseSchema(providerSchema);
        for (const field of providerFields) {
          if (field.key === "model") continue;
          const error = validateField(currentConfig.params[field.key], field);
          if (error) {
            errors[field.key] = error;
          }
        }
      }
    }

    // Validate service-level schema fields (always, when schema is available)
    if (serviceSchema?.properties) {
      const svcFields = parseSchema(serviceSchema);
      for (const field of svcFields) {
        const error = validateField(currentConfig.params[field.key], field);
        if (error) {
          errors[field.key] = error;
        }
      }
    }

    // Validate credential fields for custom component providers.
    // Credentials are stored in componentConfig.params (not serviceConfig.params).
    for (const field of fields) {
      if (!field.isCustomComponent) continue;
      const componentType = String(field.key);
      if (isExistingInstance(componentType)) continue;
      const selectedProviderId =
        currentConfig.components?.[componentType]?.providerId ?? "";
      if (!selectedProviderId) continue;
      const customSchema =
        providerParamsByType[componentType]?.[selectedProviderId];
      if (!customSchema?.properties) continue;
      const customFields = parseSchema(customSchema);
      for (const f of customFields) {
        if (f.key === "model") continue;
        const value =
          currentConfig.components?.[componentType]?.params?.[f.key];
        const error = validateField(value, f);
        if (error) {
          errors[f.key] = error;
        }
      }
    }

    return errors;
  };

  const handleApplyWithValidation = () => {
    if (hasMissingInstance(currentConfig?.components)) {
      setShowInstanceError(true);
      return;
    }
    setShowInstanceError(false);

    const errors = buildFieldErrors();

    if (Object.keys(errors).length > 0) {
      setFieldErrors(errors);
      setHasValidationError(true);
      return;
    }

    setFieldErrors({});
    setHasValidationError(false);
    setShowPasswords({});
    onApply();
  };

  const backendLabel = useMemo(() => {
    if (!inferenceComponent) return "Inference backend";
    if (inferenceComponent.type === COMPONENT_TYPES.LLM) {
      return "LLM inference backend";
    }
    const rawName = inferenceComponent.name || inferenceComponent.type || "";
    const baseName = rawName.replace(/\s*model\s*$/i, "").trim();
    if (!baseName) return "Backend";
    const capitalizedBaseName =
      baseName.charAt(0).toUpperCase() + baseName.slice(1);
    return `${capitalizedBaseName} backend`;
  }, [inferenceComponent]);

  // Compute available inference backend options based on selected model compatibility.
  // Uses llmModelsWithProviders (the model→provider map) to find which providers
  // support the currently selected model — consistent with handleLlmModelChange.
  const inferenceBackendField = useMemo(() => {
    if (!inferenceComponent || !inferenceComponentType) return null;

    const selectedModel =
      currentConfig?.components?.[inferenceComponentType]?.params?.model;

    // When no model is selected show all providers; otherwise filter to only
    // those that carry the selected model in llmModelsWithProviders.
    const supportingProviderIds = selectedModel
      ? new Set(
          llmModelsWithProviders
            .filter((opt) => opt.id === selectedModel)
            .map((opt) => opt.providerId),
        )
      : null;

    const inferenceBackendOptions = inferenceComponent.providers
      .filter((provider) =>
        supportingProviderIds ? supportingProviderIds.has(provider.id) : true,
      )
      .map((provider) => ({
        id: provider.id,
        text: provider.name,
      }));

    return {
      label: backendLabel,
      options: inferenceBackendOptions,
    };
  }, [
    inferenceComponent,
    inferenceComponentType,
    backendLabel,
    currentConfig?.components,
    llmModelsWithProviders,
  ]);

  /**
   * Handle model selection — auto-select a compatible inference backend.
   * Keeps the current backend if it supports the newly selected model;
   * otherwise switches to the first compatible backend.
   */
  const handleLlmModelChange = (fieldKey: string, newModelId: string) => {
    const supportingProviders = llmModelsWithProviders
      .filter((option) => option.id === newModelId)
      .map((option) => option.providerId);

    const currentProviderId =
      currentConfig?.components?.[fieldKey]?.providerId || "";
    const isCurrentProviderCompatible =
      supportingProviders.includes(currentProviderId);

    const newProviderId = isCurrentProviderCompatible
      ? currentProviderId
      : (supportingProviders[0] ?? "");

    const providerChanged = newProviderId !== currentProviderId;

    // When the auto-selected provider changes, clear stale credential params
    // that belonged to the old provider (same logic as the backend dropdown onChange).
    let updatedParams = currentConfig?.params;
    if (providerChanged) {
      const serviceFieldKeys = new Set(serviceFields.map((f) => f.key));
      const preservedParams: Record<string, unknown> = {};
      Object.entries(currentConfig?.params || {}).forEach(([key, value]) => {
        if (serviceFieldKeys.has(key)) {
          preservedParams[key] = value;
        }
      });
      updatedParams = preservedParams;
    }

    onUpdateConfig({
      components: {
        ...currentConfig?.components,
        [fieldKey]: {
          providerId: newProviderId,
          params: { model: newModelId },
        },
      },
      ...(providerChanged ? { params: updatedParams } : {}),
    });
  };

  // Toggle + deployed-instances table of a model field. Null when the selected provider
  // is not served by Model Management, which keeps the existing flow untouched.
  const renderModelSelector = (field: ServiceConfigField) => {
    const type = String(field.key);
    const componentConfig = currentConfig?.components?.[type];
    const instancesUrl = getInstancesUrl(
      field.deployComponent,
      componentConfig?.providerId,
    );
    if (!instancesUrl || !componentConfig) return null;

    const existing = usesExistingInstance(componentConfig);
    const update = (next: ComponentConfig) => {
      setShowInstanceError(false);
      onUpdateConfig({
        components: { ...currentConfig?.components, [type]: next },
      });
    };

    return {
      existing,
      node: (
        <div className={styles.fullWidth} key={`${type}-model-selector`}>
          <ModelInstanceSelector
            label={field.label}
            componentType={type}
            instancesUrl={instancesUrl}
            existing={existing}
            selectedInstanceId={componentConfig.instanceId}
            errorText={
              showInstanceError && !componentConfig.instanceId
                ? "Select a model instance to continue."
                : undefined
            }
            onModeChange={(mode) =>
              update(withModelMode(componentConfig, mode))
            }
            onSelect={(instance) =>
              update(withInstanceSelection(componentConfig, instance))
            }
          />
        </div>
      ),
    };
  };

  return (
    <ProductiveCard
      title={serviceName}
      description={description}
      className={styles.serviceConfigCard}
    >
      {!isEditing && (
        <div className={styles.cardEditAction}>
          <Button
            kind="ghost"
            size="sm"
            renderIcon={Edit}
            iconDescription="Edit"
            onClick={onEdit}
          >
            Edit
          </Button>
        </div>
      )}
      {isEditing && (
        <div className={styles.cardEditAction}>
          <Button
            kind="ghost"
            size="sm"
            onClick={() => {
              setHasValidationError(false);
              setShowInstanceError(false);
              setShowPasswords({});
              onCancel();
            }}
          >
            Cancel
          </Button>
          <Button kind="tertiary" size="sm" onClick={handleApplyWithValidation}>
            Apply
          </Button>
        </div>
      )}

      {!isEditing ? (
        <div className={styles.serviceConfigContent}>
          {fields.map((field) => {
            // Already-deployed model instance: show it instead of model and backend.
            const existingConfig = config.components?.[field.key];
            if (field.deployComponent && usesExistingInstance(existingConfig)) {
              const instance = existingConfig?.instance;
              return (
                <Fragment key={field.key}>
                  <div className={styles.serviceConfigItem}>
                    <span className={styles.serviceConfigItemLabel}>
                      {field.label} instance
                    </span>
                    <span className={styles.serviceConfigItemValue}>
                      {instance?.name ?? ""}
                    </span>
                  </div>
                  <div className={styles.serviceConfigItem}>
                    <span className={styles.serviceConfigItemLabel}>
                      {field.label}
                    </span>
                    <span className={styles.serviceConfigItemValue}>
                      {instance?.model ?? ""}
                    </span>
                  </div>
                  <div className={styles.serviceConfigItem}>
                    <span className={styles.serviceConfigItemLabel}>
                      {field.label} backend
                    </span>
                    <span className={styles.serviceConfigItemValue}>
                      {instance?.backend ?? ""}
                    </span>
                  </div>
                </Fragment>
              );
            }

            // Custom component: model row first, then backend row (matches LLM pattern)
            if (field.isCustomComponent) {
              const modelId = config.components?.[field.key]?.params?.model as
                string | undefined;
              const modelName =
                field.options.find((m) => m.id === modelId)?.text ??
                modelId ??
                "";
              const providerId = config.components?.[field.key]?.providerId;
              const providerName =
                field.providerOptions?.find((p) => p.id === providerId)?.text ??
                providerId ??
                "";
              const componentParams =
                config.components?.[field.key]?.params ?? {};
              const customComponentSchemas =
                providerParamsByType[String(field.key)] ?? {};
              const customProviderSchema = providerId
                ? customComponentSchemas[providerId]
                : undefined;

              // No model options and no schema → show only the backend/provider row
              // (same pattern as vector store).
              const hasModelOptions = field.options.length > 0;
              return (
                <Fragment key={field.key}>
                  {hasModelOptions && (
                    <div className={styles.serviceConfigItem}>
                      <span className={styles.serviceConfigItemLabel}>
                        {field.label}
                      </span>
                      <span className={styles.serviceConfigItemValue}>
                        {modelName}
                      </span>
                    </div>
                  )}
                  <div className={styles.serviceConfigItem}>
                    <span className={styles.serviceConfigItemLabel}>
                      {hasModelOptions ? `${field.label} Backend` : field.label}
                    </span>
                    <span className={styles.serviceConfigItemValue}>
                      {providerName}
                    </span>
                  </div>
                  {/* Credential params for the selected custom component backend (read-only).
                      Iterate schema properties (not componentParams) so required fields
                      that are still empty show "Required — Click Edit to add" instead of
                      being silently invisible. */}
                  {customProviderSchema?.properties &&
                    Object.entries(
                      customProviderSchema.properties as Record<
                        string,
                        { title?: string; format?: string; default?: unknown }
                      >,
                    )
                      .filter(([key]) => key !== "model")
                      .map(([key, property]) => {
                        const value = componentParams[key];
                        const label = property?.title || key;
                        const isPassword = property?.format === "password";
                        const isValueEmpty =
                          value === undefined ||
                          value === null ||
                          String(value).trim() === "";
                        const isRequired = Array.isArray(
                          customProviderSchema.required,
                        )
                          ? customProviderSchema.required.includes(key)
                          : false;
                        if (
                          !isValueEmpty &&
                          property?.default !== undefined &&
                          value === property.default
                        ) {
                          return null;
                        }
                        if (isValueEmpty && !isRequired) return null;

                        return (
                          <div
                            key={`${String(field.key)}-cred-${key}`}
                            className={styles.serviceConfigItem}
                          >
                            <span className={styles.serviceConfigItemLabel}>
                              {label}
                            </span>
                            <span className={styles.serviceConfigItemValue}>
                              {isValueEmpty ? (
                                <span className={styles.requiredMessage}>
                                  Required — Click Edit to add
                                </span>
                              ) : isPassword ? (
                                <>
                                  <span className={styles.apiKeyValue}>
                                    {showPasswords[
                                      `${String(field.key)}-cred-${key}`
                                    ]
                                      ? String(value)
                                      : "•".repeat(20)}
                                  </span>
                                  <Button
                                    kind="ghost"
                                    size="sm"
                                    hasIconOnly
                                    renderIcon={
                                      showPasswords[
                                        `${String(field.key)}-cred-${key}`
                                      ]
                                        ? ViewOff
                                        : View
                                    }
                                    iconDescription={
                                      showPasswords[
                                        `${String(field.key)}-cred-${key}`
                                      ]
                                        ? "Hide"
                                        : "Show"
                                    }
                                    onClick={() =>
                                      togglePasswordVisibility(
                                        `${String(field.key)}-cred-${key}`,
                                      )
                                    }
                                    className={styles.apiKeyToggle}
                                  />
                                </>
                              ) : (
                                String(value)
                              )}
                            </span>
                          </div>
                        );
                      })}
                </Fragment>
              );
            }

            let value: string | undefined;

            if (field.globalValue !== undefined) {
              value = field.globalValue;
            } else if (field.key === "version") {
              value = config.version;
            } else if (field.isModelFirst) {
              value = config.components?.[field.key]?.params?.model as
                string | undefined;
            } else if (config.components && config.components[field.key]) {
              value = config.components[field.key].providerId;
            }

            const displayValue = getDisplayName(
              String(value || ""),
              field.options,
            );
            return (
              <div key={field.key} className={styles.serviceConfigItem}>
                <span className={styles.serviceConfigItemLabel}>
                  {field.label}
                </span>
                <span className={styles.serviceConfigItemValue}>
                  {displayValue}
                </span>
              </div>
            );
          })}

          {/* Inference backend row (read-only view) */}
          {inferenceComponent &&
            inferenceComponentType &&
            (() => {
              const providerId =
                config.components?.[inferenceComponentType]?.providerId;
              if (!providerId) return null;
              if (
                usesExistingInstance(
                  config.components?.[inferenceComponentType],
                )
              )
                return null;
              const provider = inferenceComponent.providers.find(
                (p) => p.id === providerId,
              );
              if (!provider) return null;
              return (
                <div
                  key="inferenceBackend-readonly"
                  className={styles.serviceConfigItem}
                >
                  <span className={styles.serviceConfigItemLabel}>
                    {backendLabel}
                  </span>
                  <span className={styles.serviceConfigItemValue}>
                    {provider.name}
                  </span>
                </div>
              );
            })()}

          {/* Render component configuration parameters */}
          {fields.map((field) => {
            if (field.key === "version" || field.readonly) return null;
            // Custom components render their own credential rows inside the isCustomComponent
            // Fragment above — skip them here to avoid showing params twice.
            if (field.isCustomComponent) return null;

            const componentConfig = config.components?.[field.key];
            if (!componentConfig?.params) return null;
            if (usesExistingInstance(componentConfig)) return null;

            const paramsMap = providerParamsByType[field.key] || {};
            const schema = paramsMap[componentConfig.providerId];

            if (!schema?.properties) return null;

            return Object.entries(componentConfig.params)
              .filter(([key, value]) => shouldShowParam(key, value, schema))
              .map(([key, value]) => {
                const property = (
                  schema.properties as Record<
                    string,
                    { title?: string; format?: string }
                  >
                )[key];
                const label = property?.title || key;
                const isPassword = property?.format === "password";

                return (
                  <div
                    key={`${field.key}-${key}`}
                    className={styles.serviceConfigItem}
                  >
                    <span className={styles.serviceConfigItemLabel}>
                      {label}
                    </span>
                    <span className={styles.serviceConfigItemValue}>
                      {isPassword ? (
                        <>
                          <span className={styles.apiKeyValue}>
                            {showPasswords[`${field.key}-${key}`]
                              ? String(value)
                              : "•".repeat(20)}
                          </span>
                          <Button
                            kind="ghost"
                            size="sm"
                            hasIconOnly
                            renderIcon={
                              showPasswords[`${field.key}-${key}`]
                                ? ViewOff
                                : View
                            }
                            iconDescription={
                              showPasswords[`${field.key}-${key}`]
                                ? "Hide"
                                : "Show"
                            }
                            onClick={() =>
                              togglePasswordVisibility(`${field.key}-${key}`)
                            }
                            className={styles.apiKeyToggle}
                          />
                        </>
                      ) : (
                        String(value)
                      )}
                    </span>
                  </div>
                );
              });
          })}

          {/* Render inference backend service-level parameters */}
          {inferenceComponentType &&
            config.components?.[inferenceComponentType]?.providerId &&
            !usesExistingInstance(config.components[inferenceComponentType]) &&
            config.params &&
            Object.keys(config.params).length > 0 &&
            (() => {
              const inferenceProviderId =
                config.components![inferenceComponentType].providerId;
              const paramsMap =
                providerParamsByType[inferenceComponentType] || {};
              const schema = paramsMap[inferenceProviderId];

              if (!schema?.properties) return null;

              const serviceFieldKeys = new Set(serviceFields.map((f) => f.key));
              const excludeKeys = new Set(["model", ...serviceFieldKeys]);

              return Object.entries(config.params)
                .filter(
                  ([key, value]) =>
                    key in (schema.properties ?? {}) &&
                    shouldShowParam(key, value, schema, excludeKeys),
                )
                .map(([key, value]) => {
                  const property = (
                    schema.properties as Record<
                      string,
                      { title?: string; format?: string }
                    >
                  )[key];
                  const label = property?.title || key;
                  const isPassword = property?.format === "password";

                  return (
                    <div
                      key={`service-${key}`}
                      className={styles.serviceConfigItem}
                    >
                      <span className={styles.serviceConfigItemLabel}>
                        {label}
                      </span>
                      <span className={styles.serviceConfigItemValue}>
                        {isPassword ? (
                          <>
                            <span className={styles.apiKeyValue}>
                              {showPasswords[`service-${key}`]
                                ? String(value)
                                : "•".repeat(20)}
                            </span>
                            <Button
                              kind="ghost"
                              size="sm"
                              hasIconOnly
                              renderIcon={
                                showPasswords[`service-${key}`] ? ViewOff : View
                              }
                              iconDescription={
                                showPasswords[`service-${key}`]
                                  ? "Hide"
                                  : "Show"
                              }
                              onClick={() =>
                                togglePasswordVisibility(`service-${key}`)
                              }
                              className={styles.apiKeyToggle}
                            />
                          </>
                        ) : (
                          String(value)
                        )}
                      </span>
                    </div>
                  );
                });
            })()}

          {/* Render service-level schema fields (non-UI-only fields with non-default values,
              plus any required fields that are missing so they can show an error message) */}
          {serviceFields
            .filter((field) => {
              if (field.uiOnly) return false;
              if (field.controlledBy) {
                // Always show the system prompt field so the user can see the
                // current value and knows it is editable. This is only scoped to "editSystemPrompt".
                if (field.controlledBy === "editSystemPrompt") return true;
                const currentValue = config.params?.[field.key];
                const hasValue =
                  currentValue !== undefined && currentValue !== null;
                const isDifferentFromDefault =
                  hasValue && currentValue !== field.defaultValue;
                return isDifferentFromDefault;
              }
              // Always show required fields so the "Required — Click Edit to add"
              // message is visible even when the value is absent.
              if (field.validation?.required) return true;
              return config.params?.[field.key] !== undefined;
            })
            .map((field) => {
              const value = config.params?.[field.key];
              const isPassword = field.type === "password";

              const isValueEmpty =
                value === undefined ||
                value === null ||
                String(value).trim() === "";
              const isRequiredMissing =
                field.validation?.required && isValueEmpty;

              return (
                <div
                  key={`service-field-${field.key}`}
                  className={styles.serviceConfigItem}
                >
                  <span className={styles.serviceConfigItemLabel}>
                    {field.label}
                  </span>
                  <span className={styles.serviceConfigItemValue}>
                    {isRequiredMissing ? (
                      <span className={styles.requiredMessage}>
                        Required — Click Edit to add
                      </span>
                    ) : isPassword ? (
                      <>
                        <span className={styles.apiKeyValue}>
                          {showPasswords[`service-field-${field.key}`]
                            ? String(value)
                            : "•".repeat(20)}
                        </span>
                        <Button
                          kind="ghost"
                          size="sm"
                          hasIconOnly
                          renderIcon={
                            showPasswords[`service-field-${field.key}`]
                              ? ViewOff
                              : View
                          }
                          iconDescription={
                            showPasswords[`service-field-${field.key}`]
                              ? "Hide"
                              : "Show"
                          }
                          onClick={() =>
                            togglePasswordVisibility(
                              `service-field-${field.key}`,
                            )
                          }
                          className={styles.apiKeyToggle}
                        />
                      </>
                    ) : (
                      String(value)
                    )}
                  </span>
                </div>
              );
            })}
        </div>
      ) : (
        <>
          <div className={styles.serviceConfigFieldRow}>
            {fields.map((field, index) => {
              const modelSelector = renderModelSelector(field);
              const renderFieldBody = () => {
                // Custom component: model-first then backend — exactly mirrors LLM flow.
                // field.options = flat model list across all providers (ModelOption[]).
                // field.providerOptions = all providers for the backend dropdown.
                if (field.isCustomComponent) {
                  const selectedModelId = currentConfig?.components?.[field.key]
                    ?.params?.model as string | undefined;
                  const selectedModelItem =
                    field.options.find((m) => m.id === selectedModelId) ?? null;

                  const selectedProviderId =
                    currentConfig?.components?.[field.key]?.providerId ?? "";

                  // Provider schemas of this component type, used for the credential fields.
                  const componentSchemas =
                    providerParamsByType[String(field.key)] ?? {};

                  // A provider supports a model when it lists it in the model list.
                  // This handles the same model appearing in multiple providers,
                  // which the de-duplicated field.options cannot.
                  const providerSupportsModel = (
                    providerId: string,
                    modelId: string,
                  ): boolean =>
                    !!field.modelsWithProviders?.some(
                      (m) => m.id === modelId && m.providerId === providerId,
                    );
                  const supportingProviderIds = selectedModelId
                    ? new Set(
                        (field.providerOptions ?? [])
                          .filter((p) =>
                            providerSupportsModel(p.id, selectedModelId),
                          )
                          .map((p) => p.id),
                      )
                    : null;

                  const backendOptions = (field.providerOptions ?? []).filter(
                    (p) =>
                      supportingProviderIds
                        ? supportingProviderIds.has(p.id)
                        : true,
                  );

                  const selectedBackendItem =
                    backendOptions.find((p) => p.id === selectedProviderId) ??
                    null;

                  // Helper: find supporting providers for a given model.
                  const getSupportingProviders = (modelId: string): string[] =>
                    (field.providerOptions ?? [])
                      .filter((p) => providerSupportsModel(p.id, modelId))
                      .map((p) => p.id);

                  // No model options → show only the backend/provider dropdown
                  // (same single-dropdown pattern as vector store).
                  const hasModelOptions = field.options.length > 0;
                  return (
                    <div
                      key={`${String(field.key)}-custom`}
                      className={styles.componentRow}
                    >
                      {/* Model dropdown — only when model options exist */}
                      {hasModelOptions && (
                        <div>
                          <Dropdown
                            id={`${serviceName}-${String(field.key)}-model`}
                            titleText={field.label}
                            label="Choose an option"
                            invalid={!selectedModelItem}
                            invalidText={`Provide a valid ${field.label}`}
                            items={field.options}
                            itemToString={(item) => (item ? item.text : "")}
                            selectedItem={selectedModelItem}
                            onChange={({ selectedItem }) => {
                              const newModelId = selectedItem?.id ?? "";
                              const supporting =
                                getSupportingProviders(newModelId);
                              // Keep current provider if compatible, else switch to first
                              const newProviderId = supporting.includes(
                                selectedProviderId,
                              )
                                ? selectedProviderId
                                : (supporting[0] ?? "");
                              const providerChanged =
                                newProviderId !== selectedProviderId;
                              // Mirror handleLlmModelChange: preserve existing credential
                              // params when the provider hasn't changed; clear them when
                              // it has (stale credentials for the old provider are invalid).
                              const existingParams =
                                currentConfig?.components?.[field.key]
                                  ?.params ?? {};
                              const updatedParams = providerChanged
                                ? { model: newModelId }
                                : { ...existingParams, model: newModelId };
                              onUpdateConfig({
                                components: {
                                  ...currentConfig?.components,
                                  [field.key]: {
                                    providerId: newProviderId,
                                    params: updatedParams,
                                  },
                                },
                              });
                            }}
                          />
                        </div>
                      )}
                      {/* Backend/provider dropdown — always shown; label adjusts when no model */}
                      <div>
                        <Dropdown
                          id={`${serviceName}-${String(field.key)}-backend`}
                          titleText={
                            hasModelOptions
                              ? `${field.label} Backend`
                              : field.label
                          }
                          label="Choose an option"
                          invalid={!selectedBackendItem}
                          invalidText={`Provide a valid ${field.label} Backend`}
                          items={backendOptions}
                          itemToString={(item) => (item ? item.text : "")}
                          selectedItem={selectedBackendItem}
                          onChange={({ selectedItem }) => {
                            onUpdateConfig({
                              components: {
                                ...currentConfig?.components,
                                [field.key]: {
                                  providerId: selectedItem?.id ?? "",
                                  params: {
                                    model: selectedModelId ?? "",
                                  },
                                },
                              },
                            });
                          }}
                        />
                      </div>
                      {/* Credential fields for the selected custom component backend */}
                      {(() => {
                        const customProviderSchema =
                          componentSchemas[selectedProviderId];
                        const credentialKeys = customProviderSchema?.properties
                          ? Object.keys(customProviderSchema.properties).filter(
                              (key) => key !== "model",
                            )
                          : [];

                        return credentialKeys.length > 0 ? (
                          <>
                            <div className={styles.fullWidth}>
                              <h4 className={styles.cloudCredentialsTitle}>
                                {selectedBackendItem?.text
                                  ? `${selectedBackendItem.text} credentials`
                                  : "Backend credentials"}
                              </h4>
                              <DynamicSchemaFields
                                componentType={String(field.key)}
                                providerId={selectedProviderId}
                                values={
                                  currentConfig?.components?.[field.key]
                                    ?.params ?? {}
                                }
                                onChange={(params) => {
                                  setHasValidationError(false);
                                  setFieldErrors({});
                                  const customKeys = new Set(
                                    customProviderSchema
                                      ? parseSchema(customProviderSchema).map(
                                          (f) => f.key,
                                        )
                                      : [],
                                  );
                                  // Keep model and any non-schema params; overwrite
                                  // only keys belonging to this provider's schema.
                                  const mergedParams: Record<string, unknown> =
                                    {};
                                  Object.entries(
                                    currentConfig?.components?.[field.key]
                                      ?.params ?? {},
                                  ).forEach(([key, value]) => {
                                    if (!customKeys.has(key)) {
                                      mergedParams[key] = value;
                                    }
                                  });
                                  Object.entries(params).forEach(
                                    ([key, value]) => {
                                      mergedParams[key] = value;
                                    },
                                  );
                                  onUpdateConfig({
                                    components: {
                                      ...currentConfig?.components,
                                      [field.key]: {
                                        providerId: selectedProviderId,
                                        params: mergedParams,
                                      },
                                    },
                                  });
                                }}
                                providerParamsMap={
                                  componentSchemas as Record<string, JSONSchema>
                                }
                                hasValidationError={hasValidationError}
                                fieldErrors={fieldErrors}
                              />
                            </div>
                          </>
                        ) : null;
                      })()}
                    </div>
                  );
                }

                let fieldValue: string | undefined;

                if (field.globalValue !== undefined) {
                  fieldValue = field.globalValue;
                } else if (field.key === "version") {
                  fieldValue = currentConfig?.version;
                } else if (field.isModelFirst) {
                  fieldValue = currentConfig?.components?.[field.key]?.params
                    ?.model as string | undefined;
                } else if (
                  currentConfig?.components &&
                  currentConfig.components[field.key]
                ) {
                  fieldValue = currentConfig.components[field.key].providerId;
                }

                const selectedItem =
                  field.options.find(
                    (opt: { id: string; text: string }) =>
                      opt.id === fieldValue,
                  ) || null;

                return (
                  <Fragment key={`${field.key}-${index}`}>
                    <div className={field.readonly ? styles.readonlyField : ""}>
                      {field.readonly ? (
                        <TextInput
                          id={`${serviceName}-${field.key}`}
                          labelText={field.label}
                          value={selectedItem?.text || ""}
                          readOnly
                        />
                      ) : (
                        <Dropdown
                          id={`${serviceName}-${field.key}`}
                          titleText={field.label}
                          label={`Select ${field.label.toLowerCase()}`}
                          invalid={!selectedItem}
                          invalidText={`Provide a valid ${field.label}`}
                          items={field.options}
                          itemToString={(item) => (item ? item.text : "")}
                          selectedItem={selectedItem}
                          onChange={({ selectedItem }) => {
                            if (field.key === "version") {
                              onUpdateConfig({
                                version: selectedItem?.id || "",
                              });
                            } else if (
                              field.isModelFirst &&
                              inferenceComponentType &&
                              String(field.key) === inferenceComponentType
                            ) {
                              // Inference component (LLM or reranker): model-first, auto-resolve provider
                              handleLlmModelChange(
                                field.key,
                                selectedItem?.id || "",
                              );
                            } else if (field.isModelFirst) {
                              // Other model-first fields: write model directly into params
                              onUpdateConfig({
                                components: {
                                  ...currentConfig?.components,
                                  [field.key]: {
                                    providerId:
                                      currentConfig?.components?.[field.key]
                                        ?.providerId ?? "",
                                    params: {
                                      ...currentConfig?.components?.[field.key]
                                        ?.params,
                                      model: selectedItem?.id || "",
                                    },
                                  },
                                },
                              });
                            } else {
                              // DA and provider-first fields: write providerId directly
                              onUpdateConfig({
                                components: {
                                  ...currentConfig?.components,
                                  [field.key]: {
                                    providerId: selectedItem?.id || "",
                                    params:
                                      currentConfig?.components?.[field.key]
                                        ?.params ?? {},
                                  },
                                },
                              });
                            }
                          }}
                        />
                      )}
                    </div>
                    {index === 0 && <div />}
                  </Fragment>
                );
              };
              if (!modelSelector) return renderFieldBody();
              return (
                <Fragment key={`${field.key}-model-management`}>
                  {modelSelector.node}
                  {modelSelector.existing ? null : renderFieldBody()}
                </Fragment>
              );
            })}

            {/* Render inference backend dropdown and parameters */}
            {inferenceBackendField &&
              inferenceComponentType &&
              !isExistingInstance(inferenceComponentType) &&
              (() => {
                const fieldValue = inferenceComponentType
                  ? currentConfig?.components?.[inferenceComponentType]
                      ?.providerId
                  : undefined;
                const selectedItem =
                  inferenceBackendField.options.find(
                    (opt) => opt.id === fieldValue,
                  ) || null;

                return (
                  <Fragment key="inferenceBackend">
                    <div>
                      <Dropdown
                        id={`${serviceName}-inferenceBackend`}
                        titleText={inferenceBackendField.label}
                        label="Choose an option"
                        invalid={!selectedItem}
                        invalidText={`Provide a valid ${inferenceBackendField.label}`}
                        items={inferenceBackendField.options}
                        itemToString={(item) => (item ? item.text : "")}
                        selectedItem={selectedItem}
                        onChange={({ selectedItem }) => {
                          const serviceFieldKeys = new Set(
                            serviceFields.map((f) => f.key),
                          );

                          // Preserve only service-level params, clear provider-specific params
                          const preservedParams: Record<string, unknown> = {};
                          if (currentConfig?.params) {
                            Object.entries(currentConfig.params).forEach(
                              ([key, value]) => {
                                if (serviceFieldKeys.has(key)) {
                                  preservedParams[key] = value;
                                }
                              },
                            );
                          }

                          onUpdateConfig({
                            components: {
                              ...currentConfig?.components,
                              [inferenceComponentType!]: {
                                providerId: selectedItem?.id || "",
                                params:
                                  currentConfig?.components?.[
                                    inferenceComponentType!
                                  ]?.params ?? {},
                              },
                            },
                            params: preservedParams,
                          });
                        }}
                      />
                    </div>
                    {(() => {
                      const providerSchema =
                        providerParamsByType[inferenceComponentType!]?.[
                          fieldValue || ""
                        ];
                      const hasCredentialFields =
                        providerSchema?.properties &&
                        Object.keys(providerSchema.properties).filter(
                          (key) => key !== "model",
                        ).length > 0;

                      return hasCredentialFields ? (
                        <>
                          <div />
                          <div className={styles.fullWidth}>
                            <h4 className={styles.cloudCredentialsTitle}>
                              {(fieldValue || "")
                                .toLowerCase()
                                .includes("watsonx")
                                ? "Cloud credentials"
                                : "Inference credentials"}
                            </h4>
                            <DynamicSchemaFields
                              componentType={inferenceComponentType!}
                              providerId={fieldValue || ""}
                              values={currentConfig?.params || {}}
                              onChange={(params) => {
                                setHasValidationError(false);
                                setFieldErrors({});
                                const providerSchema =
                                  providerParamsByType[
                                    inferenceComponentType!
                                  ]?.[fieldValue || ""];
                                const providerKeys = new Set(
                                  providerSchema?.properties
                                    ? Object.keys(providerSchema.properties)
                                    : [],
                                );

                                const mergedParams: Record<string, unknown> =
                                  {};
                                Object.entries(
                                  currentConfig?.params || {},
                                ).forEach(([key, value]) => {
                                  if (!providerKeys.has(key)) {
                                    mergedParams[key] = value;
                                  }
                                });
                                Object.entries(params).forEach(
                                  ([key, value]) => {
                                    mergedParams[key] = value;
                                  },
                                );

                                onUpdateConfig({ params: mergedParams });
                              }}
                              providerParamsMap={
                                (providerParamsByType[
                                  inferenceComponentType!
                                ] || {}) as Record<string, JSONSchema>
                              }
                              hasValidationError={hasValidationError}
                              fieldErrors={fieldErrors}
                            />
                          </div>
                        </>
                      ) : null;
                    })()}
                  </Fragment>
                );
              })()}

            {/* Render service-level schema fields in edit mode */}
            {serviceFields.length > 0 && serviceSchema && (
              <div className={styles.fullWidth}>
                <DynamicSchemaFields
                  componentType={serviceId}
                  providerId={serviceId}
                  values={currentConfig?.params || {}}
                  onChange={(params) => {
                    setHasValidationError(false);
                    setFieldErrors({});
                    const serviceKeys = new Set(
                      serviceFields.map((f) => f.key),
                    );

                    const mergedParams: Record<string, unknown> = {};
                    Object.entries(currentConfig?.params || {}).forEach(
                      ([key, value]) => {
                        if (!serviceKeys.has(key)) {
                          mergedParams[key] = value;
                        }
                      },
                    );
                    Object.entries(params).forEach(([key, value]) => {
                      mergedParams[key] = value;
                    });

                    onUpdateConfig({ params: mergedParams });
                  }}
                  providerParamsMap={{ [serviceId]: serviceSchema }}
                  hasValidationError={hasValidationError}
                  fieldErrors={fieldErrors}
                />
              </div>
            )}
          </div>
        </>
      )}
    </ProductiveCard>
  );
};
