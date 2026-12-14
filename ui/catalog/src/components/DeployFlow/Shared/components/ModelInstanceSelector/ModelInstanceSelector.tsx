import type { FC } from "react";
import {
  Layer,
  Toggle,
  Toggletip,
  ToggletipButton,
  ToggletipContent,
} from "@carbon/react";
import { Information } from "@carbon/icons-react";
import type { ModelDeployment } from "@/types/api.types";
import { DeployedInstancesTable } from "../DeployedInstancesTable/DeployedInstancesTable";
import styles from "./ModelInstanceSelector.module.scss";

export interface ModelInstanceSelectorProps {
  /** Component label, e.g. "Embedding model"; used in the toggle text. */
  label: string;
  componentType: string;
  /** `instances.url` of the selected provider. */
  instancesUrl: string;
  /** True when an existing instance is used (toggle off). */
  existing: boolean;
  selectedInstanceId?: string;
  /** Shown under the table when set (for example, Save without a selection). */
  errorText?: string;
  onModeChange: (mode: "new" | "existing") => void;
  /** An instance was picked. */
  onSelect: (instance: ModelDeployment) => void;
}

/**
 * "Register new <model> instance" toggle. On (default) keeps the existing deploy
 * flow, rendered by the parent. Off shows the already-deployed instances to pick from.
 */
export const ModelInstanceSelector: FC<ModelInstanceSelectorProps> = ({
  label,
  componentType,
  instancesUrl,
  existing,
  selectedInstanceId,
  errorText,
  onModeChange,
  onSelect,
}) => {
  const text = `Register new ${label} instance`;

  return (
    <div className={styles.selector}>
      <div className={styles.toggleRow}>
        <Toggle
          id={`${componentType}-register-new-toggle`}
          size="sm"
          labelText={text}
          hideLabel
          toggled={!existing}
          onToggle={(checked: boolean) =>
            onModeChange(checked ? "new" : "existing")
          }
        />
        <Toggletip align="bottom-start" autoAlign>
          <ToggletipButton label="Additional information">
            <Information />
          </ToggletipButton>
          <ToggletipContent>
            <p>
              Decide to register a new model and backend pair as part of the new
              service or reuse an existing registered model.
            </p>
          </ToggletipContent>
        </Toggletip>
      </div>
      {existing && (
        // Layer lifts the table one level so it is white on the gray service card.
        <Layer className={styles.table}>
          <DeployedInstancesTable
            instancesUrl={instancesUrl}
            componentType={componentType}
            selectedInstanceId={selectedInstanceId}
            onSelect={onSelect}
            onRegisterNew={() => onModeChange("new")}
          />
          {errorText && <p className={styles.error}>{errorText}</p>}
        </Layer>
      )}
    </div>
  );
};
