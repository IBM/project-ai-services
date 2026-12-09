import { useEffect, useMemo, useState, type FC, type ReactNode } from "react";
import {
  Button,
  Checkbox,
  Dropdown,
  FilterableMultiSelect,
  InlineNotification,
  Layer,
  RadioButton,
  RadioButtonGroup,
  SkeletonPlaceholder,
  Tag,
  TextInput,
  Toggletip,
  ToggletipButton,
  ToggletipContent,
} from "@carbon/react";
import { ProductiveCard } from "@carbon/ibm-products";
import { Edit, Information } from "@carbon/icons-react";
import type {
  DatasourceUiCopy,
  JSONSchema,
  ServiceDeployOptions,
} from "@/types/api.types";
import {
  getDatasourceFields,
  getFieldDefault,
  type ParsedField,
} from "@/utils/schemaParser";
import styles from "../DeployFlow.shared.module.scss";
import stepStyles from "./ServiceDatasourceStep.module.scss";
import type { DeployFormData, DropdownItem } from "../types";
import { useConnectorDropdownItems } from "../hooks/useConnectorDropdownItems";
import { useDatasourceFieldOptions } from "../hooks/useDatasourceFieldOptions";
import {
  areRequiredFieldsFilled,
  clearDependentFields,
  getTakenValues,
  isFilledValue,
  orderByDependency,
  releaseSharedSourceValues,
  resolveDatasourceUrl,
} from "../utils/datasourceFields";

const NOT_SET = "Not set";

// Neutral card copy used when the service's metadata provides none
const DEFAULT_SOURCE_CARD_TITLE = "Data connector";
const DEFAULT_PREFS_CARD_TITLE = "Preferences";

// Label for a field in the read-only view: the service's short label, else the schema title without "(optional)"
// TODO(backend): x-ui-summary-label - a short per-field label, parsed into ParsedField in schemaParser.ts.
// Once the backend provides it, remove the summary_label_* keys and the key map below.
function summaryLabel(field: ParsedField, copy?: DatasourceUiCopy): string {
  const labels: Record<string, string | undefined> = {
    retrainOnNewData: copy?.summary_label_retrain_on_new_data,
    schedule: copy?.summary_label_schedule,
  };
  return labels[field.key] ?? field.label.replace(/\s*\(optional\)$/i, "");
}

interface ServiceDatasourceStepProps {
  title: string;
  formData: DeployFormData;
  onChange: (updates: Partial<DeployFormData>) => void;
  // Reports whether the step currently blocks Deploy (unfinished or invalid).
  onComponentError?: (hasError: boolean) => void;
  deployOptions: ServiceDeployOptions;
  serviceId: string;
  serviceSchema: JSONSchema | null;
}

interface SourceDraft {
  connectorId: string;
  values: Record<string, unknown>;
}

// Renders a value for the read-only view
function formatValue(value: unknown): string {
  if (Array.isArray(value))
    return value.length > 0 ? value.join(", ") : NOT_SET;
  return isFilledValue(value) ? String(value) : NOT_SET;
}

// Card with a read-only summary and an Edit / Cancel + Apply form, like the service config card
const DatasourceCard: FC<{
  title: string;
  description?: string;
  isEditing: boolean;
  onEdit: () => void;
  onApply: () => void;
  onCancel: () => void;
  summary: ReactNode;
  children: ReactNode;
}> = ({
  title,
  description,
  isEditing,
  onEdit,
  onApply,
  onCancel,
  summary,
  children,
}) => (
  <ProductiveCard
    title={title}
    description={description}
    className={`${styles.serviceConfigCard} ${stepStyles.datasourceCard}`}
  >
    <div className={styles.cardEditAction}>
      {isEditing ? (
        <>
          <Button
            kind="ghost"
            size="sm"
            onClick={onCancel}
            aria-label={`Cancel editing ${title}`}
          >
            Cancel
          </Button>
          <Button
            kind="tertiary"
            size="sm"
            onClick={onApply}
            aria-label={`Apply ${title}`}
          >
            Apply
          </Button>
        </>
      ) : (
        <Button
          kind="ghost"
          size="sm"
          renderIcon={Edit}
          iconDescription="Edit"
          onClick={onEdit}
          aria-label={`Edit ${title}`}
        >
          Edit
        </Button>
      )}
    </div>
    {isEditing ? (
      children
    ) : (
      <div className={styles.serviceConfigContent}>{summary}</div>
    )}
  </ProductiveCard>
);

// One label/value row of a read-only summary
const SummaryRow: FC<{ label: string; value: string }> = ({ label, value }) => (
  <div className={styles.serviceConfigItem}>
    <span className={styles.serviceConfigItemLabel}>{label}</span>
    <span className={styles.serviceConfigItemValue}>{value}</span>
  </div>
);

// Dropdown or multi-select whose options come from the field's x-datasource-data URL
const DatasourceDataField: FC<{
  field: ParsedField;
  fields: ParsedField[];
  connectorId: string;
  values: Record<string, unknown>;
  showError: boolean;
  onChange: (key: string, value: unknown) => void;
}> = ({ field, fields, connectorId, values, showError, onChange }) => {
  const spec = field.datasourceData;
  const url = spec ? resolveDatasourceUrl(spec, connectorId, values) : null;
  const {
    options: loadedOptions,
    loading,
    error,
  } = useDatasourceFieldOptions(url);
  // Values chosen in a sibling field fed by the same source are not offered again
  const taken = getTakenValues(field, fields, values);
  const options = loadedOptions.filter((option) => !taken.has(option));

  const value = values[field.key];
  const isMissing =
    showError && !!field.validation?.required && !isFilledValue(value);
  const invalid = !!error || isMissing;
  const invalidText = error ?? `${field.label} is required`;
  const id = `datasource-field-${field.key}`;
  const placeholder = loading ? "Loading options" : "Choose an option";

  if (spec?.multiple || field.type === "array") {
    const selected = Array.isArray(value) ? (value as string[]) : [];
    return (
      <div>
        <FilterableMultiSelect
          id={id}
          titleText={field.label}
          placeholder={placeholder}
          items={options}
          itemToString={(item) => item ?? ""}
          selectedItems={selected}
          disabled={!url || loading}
          invalid={invalid}
          invalidText={invalidText}
          selectionFeedback="top-after-reopen"
          onChange={({ selectedItems }) =>
            onChange(field.key, selectedItems ?? [])
          }
        />
        {selected.length > 0 && (
          <div className={stepStyles.selectedTags}>
            {selected.map((item) => (
              <Tag key={item} type="cool-gray" size="md">
                {item}
              </Tag>
            ))}
          </div>
        )}
      </div>
    );
  }

  return (
    <Dropdown
      id={id}
      titleText={field.label}
      label={placeholder}
      items={options}
      itemToString={(item) => item ?? ""}
      selectedItem={typeof value === "string" && value ? value : null}
      disabled={!url || loading}
      invalid={invalid}
      invalidText={invalidText}
      onChange={({ selectedItem }) => onChange(field.key, selectedItem ?? "")}
    />
  );
};

// Schema-driven "connect data connectors" step: one connector plus the fields the service schema marks x-ui-datasource-param
export const ServiceDatasourceStep: FC<ServiceDatasourceStepProps> = ({
  title,
  formData,
  onChange,
  onComponentError,
  deployOptions,
  serviceId,
  serviceSchema,
}) => {
  const fields = useMemo(
    () => getDatasourceFields(serviceSchema),
    [serviceSchema],
  );
  // Schema property order is not reliable, so order by dependency and required-ness
  const sourceFields = useMemo(
    () => orderByDependency(fields.filter((f) => f.datasourceData)),
    [fields],
  );
  const prefFields = useMemo(
    () => fields.filter((f) => !f.datasourceData),
    [fields],
  );

  const selectionRequired = deployOptions.datasource?.required === true;
  const copy = deployOptions.datasource?.ui?.texts;
  const serviceConfig = formData.services[serviceId];
  const params = useMemo(
    () => serviceConfig?.params ?? {},
    [serviceConfig?.params],
  );
  const committedConnectorId = formData.dataSources?.[0] ?? "";

  const { items, loading, fetchError } = useConnectorDropdownItems(
    true,
    deployOptions.id,
  );

  // Open for editing until a data connector has been applied
  const [editingSource, setEditingSource] = useState(!committedConnectorId);
  const [sourceDraft, setSourceDraft] = useState<SourceDraft>({
    connectorId: committedConnectorId,
    values: params,
  });
  const [showSourceErrors, setShowSourceErrors] = useState(false);
  const [editingPrefs, setEditingPrefs] = useState(false);
  const [prefsDraft, setPrefsDraft] = useState<Record<string, unknown>>(params);

  const isComplete = committedConnectorId
    ? areRequiredFieldsFilled(fields, params)
    : !selectionRequired;
  const blocksDeploy =
    !!fetchError || editingSource || editingPrefs || !isComplete;

  // Propagate block state to the parent so the Deploy button can be disabled.
  useEffect(() => {
    onComponentError?.(blocksDeploy);
  }, [blocksDeploy, onComponentError]);

  // Writes a card's values into the service params; empty values are dropped so they are never submitted
  const commit = (
    cardFields: ParsedField[],
    values: Record<string, unknown>,
    extra: Partial<DeployFormData> = {},
  ) => {
    if (!serviceConfig) return;
    const nextParams = { ...serviceConfig.params };
    for (const field of cardFields) {
      if (isFilledValue(values[field.key])) {
        nextParams[field.key] = values[field.key];
      } else {
        delete nextParams[field.key];
      }
    }
    onChange({
      ...extra,
      services: {
        ...formData.services,
        [serviceId]: { ...serviceConfig, params: nextParams },
      },
    });
  };

  const handleEditSource = () => {
    setSourceDraft({ connectorId: committedConnectorId, values: params });
    setShowSourceErrors(false);
    setEditingSource(true);
  };

  const handleApplySource = () => {
    const complete =
      !!sourceDraft.connectorId &&
      areRequiredFieldsFilled(sourceFields, sourceDraft.values);
    if (!complete) {
      setShowSourceErrors(true);
      return;
    }
    commit(sourceFields, sourceDraft.values, {
      dataSources: [sourceDraft.connectorId],
      uploadFromSourceEnabled: true,
    });
    setEditingSource(false);
  };

  // Switching connector invalidates every option list, so the dependent values are cleared
  const handleConnectorChange = (connectorId: string) => {
    setSourceDraft((prev) => ({
      connectorId,
      values: clearDependentFields(sourceFields, null, prev.values),
    }));
  };

  const handleSourceValueChange = (key: string, value: unknown) => {
    setSourceDraft((prev) => ({
      ...prev,
      values: releaseSharedSourceValues(
        sourceFields,
        key,
        clearDependentFields(sourceFields, key, {
          ...prev.values,
          [key]: value,
        }),
      ),
    }));
  };

  const handleEditPrefs = () => {
    setPrefsDraft(params);
    setEditingPrefs(true);
  };

  const handleApplyPrefs = () => {
    commit(prefFields, prefsDraft);
    setEditingPrefs(false);
  };

  // A controller is on when the field it controls holds a value (ui-only toggles are never submitted)
  const isControllerOn = (
    controllerKey: string,
    values: Record<string, unknown>,
  ): boolean => {
    const controller = prefFields.find((f) => f.key === controllerKey);
    if (!controller) return true;
    return controller.controls
      ? isFilledValue(values[controller.controls])
      : Boolean(values[controller.key]);
  };

  const isFieldVisible = (
    field: ParsedField,
    values: Record<string, unknown>,
  ): boolean =>
    !field.controlledBy || isControllerOn(field.controlledBy, values);

  const handleToggleController = (field: ParsedField, checked: boolean) => {
    const controlledKey = field.controls;
    if (!controlledKey) return;
    const controlled = prefFields.find((f) => f.key === controlledKey);
    setPrefsDraft((prev) => {
      const next = { ...prev };
      if (checked && controlled) {
        next[controlledKey] = getFieldDefault(controlled);
      } else {
        delete next[controlledKey];
      }
      return next;
    });
  };

  const renderPrefField = (field: ParsedField) => {
    if (!isFieldVisible(field, prefsDraft)) return null;
    const id = `datasource-pref-${field.key}`;
    const value = prefsDraft[field.key];

    if (field.type === "boolean") {
      return (
        <Checkbox
          key={field.key}
          id={id}
          labelText={field.label}
          helperText={field.description}
          checked={
            field.uiOnly
              ? isControllerOn(field.key, prefsDraft)
              : Boolean(value)
          }
          onChange={(event) =>
            field.uiOnly
              ? handleToggleController(field, event.target.checked)
              : setPrefsDraft((prev) => ({
                  ...prev,
                  [field.key]: event.target.checked,
                }))
          }
        />
      );
    }

    if (field.type === "dropdown" && field.options) {
      return (
        <RadioButtonGroup
          key={field.key}
          name={id}
          legendText={field.label}
          orientation="vertical"
          valueSelected={String(value ?? "")}
          onChange={(selection) =>
            setPrefsDraft((prev) => ({ ...prev, [field.key]: selection }))
          }
        >
          {field.options.map((option) => (
            <RadioButton
              key={option.id}
              id={`${id}-${option.id}`}
              labelText={option.text}
              value={option.id}
            />
          ))}
        </RadioButtonGroup>
      );
    }

    return (
      <TextInput
        key={field.key}
        id={id}
        labelText={field.label}
        value={String(value ?? "")}
        onChange={(event) =>
          setPrefsDraft((prev) => ({
            ...prev,
            [field.key]: event.target.value,
          }))
        }
      />
    );
  };

  // Read-only value of a preference field
  const prefSummaryValue = (field: ParsedField): string => {
    if (field.uiOnly && field.type === "boolean") {
      return isControllerOn(field.key, params) ? "Yes" : "No";
    }
    const value = params[field.key];
    const option = field.options?.find((o) => o.id === value);
    return option ? option.text : formatValue(value);
  };

  const committedItem = items.find((item) => item.id === committedConnectorId);
  const selectedItem: DropdownItem | null =
    items.find((item) => item.id === sourceDraft.connectorId) ?? null;

  const connectorLabel = (
    <div className={styles.labelWithInfo}>
      <span>Data connector</span>
      {copy?.source_card_connector_tooltip && (
        <Toggletip align="top">
          <ToggletipButton label="Additional information">
            <Information />
          </ToggletipButton>
          <ToggletipContent>
            <p>{copy.source_card_connector_tooltip}</p>
          </ToggletipContent>
        </Toggletip>
      )}
    </div>
  );

  const renderConnectorSelect = () => {
    if (loading) {
      return <SkeletonPlaceholder className={stepStyles.fieldSkeleton} />;
    }
    if (fetchError) {
      return (
        <InlineNotification
          kind="error"
          role="alert"
          title="Failed to load data connectors"
          subtitle={fetchError}
          lowContrast
          hideCloseButton
        />
      );
    }
    if (items.length === 0) {
      return (
        <InlineNotification
          kind="info"
          title="No data connectors available"
          subtitle="Add a data connector that this service supports in the Connectors panel."
          lowContrast
          hideCloseButton
        />
      );
    }
    return (
      <Dropdown
        id="service-datasource-connector"
        titleText={connectorLabel}
        label="Choose an option"
        items={items}
        itemToString={(item) => item?.label ?? ""}
        selectedItem={selectedItem}
        invalid={showSourceErrors && !sourceDraft.connectorId}
        invalidText="Select a data connector"
        onChange={({ selectedItem: next }) =>
          handleConnectorChange(next?.id ?? "")
        }
      />
    );
  };

  return (
    <>
      <div className={styles.stepHeader}>
        <h2 className={styles.stepTitle}>{title}</h2>
      </div>

      <div className={styles.formSection}>
        <DatasourceCard
          title={copy?.source_card_title ?? DEFAULT_SOURCE_CARD_TITLE}
          description={
            copy?.source_card_description ??
            `Connect a data connector for ${deployOptions.name}.`
          }
          isEditing={editingSource}
          onEdit={handleEditSource}
          onApply={handleApplySource}
          onCancel={() => setEditingSource(false)}
          summary={
            <>
              <SummaryRow
                label="Data connector"
                value={committedItem?.label ?? NOT_SET}
              />
              {sourceFields.map((field) => (
                <SummaryRow
                  key={field.key}
                  label={summaryLabel(field, copy)}
                  value={formatValue(params[field.key])}
                />
              ))}
            </>
          }
        >
          <Layer>
            <div className={stepStyles.sourceFields}>
              <div className={stepStyles.fullRow}>
                {renderConnectorSelect()}
              </div>
              {sourceFields.length > 0 &&
                (copy?.source_card_dataset_heading ||
                  copy?.source_card_dataset_description) && (
                  <div className={stepStyles.fullRow}>
                    {copy.source_card_dataset_heading && (
                      <h3 className={stepStyles.groupHeading}>
                        {copy.source_card_dataset_heading}
                      </h3>
                    )}
                    {copy.source_card_dataset_description && (
                      <p className={stepStyles.groupDescription}>
                        {copy.source_card_dataset_description}
                      </p>
                    )}
                  </div>
                )}
              {sourceFields.map((field) => (
                // Multi-selects and optional fields take a full row; required fields pair up
                <div
                  key={field.key}
                  className={
                    field.type === "array" || !field.validation?.required
                      ? stepStyles.fullRow
                      : undefined
                  }
                >
                  <DatasourceDataField
                    field={field}
                    fields={sourceFields}
                    connectorId={sourceDraft.connectorId}
                    values={sourceDraft.values}
                    showError={showSourceErrors}
                    onChange={handleSourceValueChange}
                  />
                </div>
              ))}
            </div>
          </Layer>
        </DatasourceCard>

        {prefFields.length > 0 && (
          <DatasourceCard
            title={copy?.preferences_card_title ?? DEFAULT_PREFS_CARD_TITLE}
            description={copy?.preferences_card_description}
            isEditing={editingPrefs}
            onEdit={handleEditPrefs}
            onApply={handleApplyPrefs}
            onCancel={() => setEditingPrefs(false)}
            summary={prefFields
              .filter((field) => isFieldVisible(field, params))
              .map((field) => (
                <SummaryRow
                  key={field.key}
                  label={summaryLabel(field, copy)}
                  value={prefSummaryValue(field)}
                />
              ))}
          >
            <div className={stepStyles.fields}>
              {prefFields.map((field) => renderPrefField(field))}
            </div>
          </DatasourceCard>
        )}
      </div>
    </>
  );
};
