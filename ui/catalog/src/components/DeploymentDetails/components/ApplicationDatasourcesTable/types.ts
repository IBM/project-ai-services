import type { DataTableHeader } from "@carbon/react";
import type { DatasourceColumn } from "@/types/api.types";
import type {
  BaseTableState,
  SharedTableAction,
} from "@/components/Table/types";
import {
  handleSharedTableAction,
  isSharedTableAction,
  setLoading,
} from "@/components/Table/utils/reducerUtils";

export type { DatasourceSyncStatus as ApplicationDatasourceStatus } from "@/types/api.types";

export interface ApplicationDatasourceRow {
  id: string;
  name: string;
  status: string;
  /** Required by Carbon DataTable — kept as empty string for the actions column */
  actions: string;
  /** One entry per dot path of the list item, e.g. `provider.name`, `service_details.total_files` */
  [path: string]: string;
}

export interface AppState extends BaseTableState<ApplicationDatasourceRow> {
  /** Error message shown inside the Remove modal */
  modalDeleteError: string;
}

export const ACTION_TYPES = {
  FETCH_DATASOURCES_SUCCESS: "FETCH_DATASOURCES_SUCCESS",
  SET_MODAL_DELETE_ERROR: "SET_MODAL_DELETE_ERROR",
} as const;

export type AppAction =
  | {
      type: typeof ACTION_TYPES.FETCH_DATASOURCES_SUCCESS;
      payload: {
        rows: ApplicationDatasourceRow[];
        total: number;
      };
    }
  | { type: typeof ACTION_TYPES.SET_MODAL_DELETE_ERROR; payload: string };

const ACTIONS_HEADER: DataTableHeader = { header: "", key: "actions" };

// Columns shown when the service's metadata declares none
export const DEFAULT_COLUMNS: DatasourceColumn[] = [
  { key: "name", label: "Name" },
  { key: "status", label: "Status" },
  { key: "provider.name", label: "Source type" },
  { key: "message", label: "Messages" },
];

/** Builds the table headers in the order the service declares, plus the Remove column when allowed */
export function buildHeaders(
  columns: DatasourceColumn[],
  showActions: boolean,
): DataTableHeader[] {
  return [
    ...columns.map(({ key, label }) => ({ header: label, key })),
    ...(showActions ? [ACTIONS_HEADER] : []),
  ];
}

/** Builds the column visibility with every given column shown */
export function buildDefaultVisibleColumns(
  columns: DatasourceColumn[],
): Record<string, boolean> {
  return Object.fromEntries(columns.map(({ key }) => [key, true]));
}

export const INITIAL_STATE: AppState = {
  modalDeleteError: "",
  search: "",
  page: 1,
  pageSize: 20,
  totalItems: 0,
  isDeleteDialogOpen: false,
  confirmValue: "",
  rowsData: [],
  selectedRowId: null,
  toastOpen: false,
  deleteErrorMessage: "",
  deleteErrorRowName: "",
  isDeleting: false,
  hasError: false,
  isExportDialogOpen: false,
  isExporting: false,
  csvFileName: "",
  exportErrorMessage: "",
  visibleColumns: {},
  exportToastOpen: false,
  exportToastMessage: "",
  exportToastKind: "success",
  isLoading: true,
  fetchError: null,
};

function ownCases(state: AppState, action: AppAction): AppState {
  switch (action.type) {
    case ACTION_TYPES.FETCH_DATASOURCES_SUCCESS:
      return {
        ...state,
        ...setLoading(false),
        rowsData: action.payload.rows,
        totalItems: action.payload.total,
        fetchError: null,
      };
    case ACTION_TYPES.SET_MODAL_DELETE_ERROR:
      return { ...state, modalDeleteError: action.payload };
    default:
      return state;
  }
}

export const appReducer = (
  state: AppState,
  action: AppAction | SharedTableAction,
): AppState => {
  if (isSharedTableAction(action)) {
    return handleSharedTableAction(state, action) ?? state;
  }
  return ownCases(state, action);
};
