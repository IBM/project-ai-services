import type { DataTableHeader } from "@carbon/react";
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

/** Prefix of row keys that hold a flattened `service_details` entry */
export const DETAIL_KEY_PREFIX = "sd_";

export interface ApplicationDatasourceRow {
  id: string;
  name: string;
  source_type: string;
  status: string;
  messages: string;
  /** Required by Carbon DataTable — kept as empty string for the actions column */
  actions: string;
  /** One `sd_<key>` entry per `service_details` field the service reported */
  [detailKey: string]: string;
}

export interface AppState extends BaseTableState<ApplicationDatasourceRow> {
  /** Error message shown inside the Remove modal */
  modalDeleteError: string;
  /** `sd_<key>` columns seen so far; kept so columns survive an empty page */
  detailKeys: string[];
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

const NAME_HEADER: DataTableHeader = { header: "Name", key: "name" };
const STATUS_HEADER: DataTableHeader = { header: "Status", key: "status" };
const SOURCE_TYPE_HEADER: DataTableHeader = {
  header: "Source type",
  key: "source_type",
};
const MESSAGES_HEADER: DataTableHeader = {
  header: "Messages",
  key: "messages",
};
const ACTIONS_HEADER: DataTableHeader = { header: "", key: "actions" };

// Bookkeeping timestamps are not part of the table design, so they get no column.
const BOOKKEEPING_KEY = /(^|_)(created|updated|attached)_at$/;

// Turns a service_details key into a column label, e.g. "last_sync_at" -> "Last sync".
function detailLabel(detailKey: string): string {
  const words = detailKey.replace(/_at$/, "").replace(/_/g, " ").trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** Collects the displayable service_details keys present in the rows, in first-seen order */
export function getDetailKeys(rows: ApplicationDatasourceRow[]): string[] {
  const keys: string[] = [];
  rows.forEach((row) => {
    Object.keys(row).forEach((key) => {
      if (
        key.startsWith(DETAIL_KEY_PREFIX) &&
        !BOOKKEEPING_KEY.test(key.slice(DETAIL_KEY_PREFIX.length)) &&
        !keys.includes(key)
      ) {
        keys.push(key);
      }
    });
  });
  return keys;
}

/** Row key of the target column a service may report in `service_details` */
export const TARGET_COLUMN_KEY = `${DETAIL_KEY_PREFIX}target_column`;

export interface HeaderOptions {
  /** Include the Remove column */
  showActions: boolean;
  /** Fixed-source view: rows are named by target column, so the datasource
   *  type and target-column columns are redundant */
  fixedSource: boolean;
}

// True for timestamp detail columns (e.g. sd_last_trained_at)
const isTimestampKey = (key: string): boolean => key.endsWith("_at");

/** Builds the table headers; service columns sit before Messages, timestamps last */
export function buildHeaders(
  detailKeys: string[],
  { showActions, fixedSource }: HeaderOptions,
): DataTableHeader[] {
  const shown = detailKeys.filter(
    (key) => !(fixedSource && key === TARGET_COLUMN_KEY),
  );
  const ordered = [
    ...shown.filter((key) => !isTimestampKey(key)),
    ...shown.filter(isTimestampKey),
  ];
  const detailHeaders = ordered.map((key) => ({
    header: detailLabel(key.slice(DETAIL_KEY_PREFIX.length)),
    key,
  }));
  return [
    NAME_HEADER,
    STATUS_HEADER,
    ...(fixedSource ? [] : [SOURCE_TYPE_HEADER]),
    ...detailHeaders,
    MESSAGES_HEADER,
    ...(showActions ? [ACTIONS_HEADER] : []),
  ];
}

/** Builds the initial column visibility for the given service_details keys */
export function buildDefaultVisibleColumns(
  detailKeys: string[],
): Record<string, boolean> {
  const visible: Record<string, boolean> = {
    name: true,
    status: true,
    source_type: true,
    messages: true,
  };
  detailKeys.forEach((key) => {
    visible[key] = true;
  });
  return visible;
}

export const DEFAULT_VISIBLE_COLUMNS: Record<string, boolean> =
  buildDefaultVisibleColumns([]);

export const INITIAL_STATE: AppState = {
  modalDeleteError: "",
  detailKeys: [],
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
  visibleColumns: { ...DEFAULT_VISIBLE_COLUMNS },
  exportToastOpen: false,
  exportToastMessage: "",
  exportToastKind: "success",
  isLoading: true,
  fetchError: null,
};

function ownCases(state: AppState, action: AppAction): AppState {
  switch (action.type) {
    case ACTION_TYPES.FETCH_DATASOURCES_SUCCESS: {
      const newKeys = getDetailKeys(action.payload.rows).filter(
        (key) => !state.detailKeys.includes(key),
      );
      return {
        ...state,
        ...setLoading(false),
        rowsData: action.payload.rows,
        totalItems: action.payload.total,
        fetchError: null,
        detailKeys: [...state.detailKeys, ...newKeys],
        // Seed visibility for newly discovered columns without touching user toggles
        visibleColumns: {
          ...buildDefaultVisibleColumns(newKeys),
          ...state.visibleColumns,
        },
      };
    }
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
