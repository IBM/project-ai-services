import type { Dispatch, ReactElement } from "react";
import { Button } from "@carbon/react";
import { TrashCan } from "@carbon/icons-react";
import type { AppAction } from "./types";
import type { SharedTableAction } from "@/components/Table/types";
import {
  StatusCell,
  MessageCell,
} from "@/components/Table/components/CellRenderers";

export { StatusCell, MessageCell };

interface CellRendererProps {
  value: unknown;
  rowId: string;
  dispatch: Dispatch<AppAction | SharedTableAction>;
  rowData?: { status?: string; name?: string };
}

type RendererFn = (props: CellRendererProps) => ReactElement | null;

export const DeleteCell = ({ rowId, dispatch }: CellRendererProps) => (
  <Button
    hasIconOnly
    kind="ghost"
    size="sm"
    renderIcon={TrashCan}
    iconDescription="Remove"
    onClick={() =>
      dispatch({ type: "SHARED_OPEN_DELETE_DIALOG", payload: rowId })
    }
  />
);

// TODO(backend): datasource.ui.status_tones - let each service declare its status vocabulary
// and pass it to StatusCell / MessageCell through their statusMap prop.
export const CELL_RENDERERS: Record<string, RendererFn> = {
  status: StatusCell as RendererFn,
  message: MessageCell as RendererFn,
  actions: DeleteCell as RendererFn,
};
