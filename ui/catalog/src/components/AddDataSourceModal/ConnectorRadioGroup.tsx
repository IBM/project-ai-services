import { RadioButton, RadioButtonGroup } from "@carbon/react";
import type { ConnectorField } from "./schemaUtils";
import ConnectorFieldLabel from "./ConnectorFieldLabel";

interface ConnectorRadioGroupProps {
  field: ConnectorField;
  id: string;
  value: string | string[] | boolean | undefined;
  error?: string;
  disabled: boolean;
  onChange: (value: string | boolean) => void;
}

/**
 * Shared schema-driven radio button group with per-option warning text support.
 * Used by AddDataSourceModal and ConnectorDetailsPanel.
 */
const ConnectorRadioGroup = ({
  field,
  id,
  value,
  error,
  disabled,
  onChange,
}: ConnectorRadioGroupProps) => {
  const options = field.radioOptions ?? [];
  const selectedStr =
    value !== undefined && value !== "" && !Array.isArray(value)
      ? String(value)
      : undefined;
  const selectedOption = options.find(
    (opt) => String(opt.value) === selectedStr,
  );
  const warningText = selectedOption?.warning;

  return (
    <RadioButtonGroup
      name={id}
      legendText={
        <ConnectorFieldLabel
          text={field.label}
          description={field.description}
        />
      }
      orientation="vertical"
      valueSelected={selectedStr}
      invalid={!!error}
      invalidText={error}
      warn={!!warningText}
      warnText={warningText}
      disabled={disabled}
      onChange={(selection) => {
        const matched = options.find(
          (opt) => String(opt.value) === String(selection),
        );
        onChange(matched ? matched.value : String(selection));
      }}
    >
      {options.map((option) => (
        <RadioButton
          key={String(option.value)}
          id={`${id}-${String(option.value)}`}
          labelText={option.label}
          value={String(option.value)}
        />
      ))}
    </RadioButtonGroup>
  );
};

export default ConnectorRadioGroup;
