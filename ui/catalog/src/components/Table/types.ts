import type { DataTableHeader } from "@carbon/react";

export interface BaseTableRow {
  id: string;
  status: string;
}

export type RowStatus =
  | "Initializing"
  | "Downloading"
  | "Deploying"
  | "Running"
  | "Deleting"
  | "Stopped"
  | "Error";

export type TableHeaders = DataTableHeader[];

export interface BaseTableState<TRow extends BaseTableRow = BaseTableRow> {
  // Rows
  rowsData: TRow[];

  // Search
  search: string;

  // Pagination
  page: number;
  pageSize: number;
  totalItems: number;

  // Delete dialog
  isDeleteDialogOpen: boolean;
  /** The value the user has typed in the name-match confirmation input. */
  confirmValue: string;
  selectedRowId: string | null;

  // Delete error toast
  toastOpen: boolean;
  deleteErrorMessage: string;
  deleteErrorRowName: string;
  isDeleting: boolean;
  hasError: boolean;

  // Export dialog
  isExportDialogOpen: boolean;
  isExporting: boolean;
  csvFileName: string;
  exportErrorMessage: string;

  // Column visibility
  visibleColumns: Record<string, boolean>;

  // Export result toast
  exportToastOpen: boolean;
  exportToastMessage: string;
  exportToastKind: "success" | "error";

  isLoading: boolean;
  fetchError: string | null;
}

// ─── Shared action union ──────────────────────────────────────────────────────

export type SharedTableAction =
  | { type: "SHARED_SET_SEARCH"; payload: string }
  | { type: "SHARED_SET_PAGE"; payload: number }
  | { type: "SHARED_SET_PAGE_SIZE"; payload: number }
  | { type: "SHARED_OPEN_DELETE_DIALOG"; payload: string }
  | { type: "SHARED_CLOSE_DELETE_DIALOG" }
  | { type: "SHARED_SET_CONFIRM_VALUE"; payload: string }
  | { type: "SHARED_SET_SELECTED_ROW_ID"; payload: string | null }
  | { type: "SHARED_SET_LOADING"; payload: boolean }
  | {
      type: "SHARED_SHOW_ERROR";
      payload: { message: string; rowName?: string };
    }
  | { type: "SHARED_HIDE_ERROR" }
  /** Dismiss the error toast and reopen the delete dialog for the same row, if it still exists. */
  | { type: "SHARED_RETRY_DELETE" }
  | { type: "SHARED_OPEN_EXPORT_DIALOG" }
  | { type: "SHARED_CLOSE_EXPORT_DIALOG" }
  | { type: "SHARED_SET_CSV_FILENAME"; payload: string }
  | { type: "SHARED_SET_EXPORT_ERROR"; payload: string }
  | { type: "SHARED_CLEAR_EXPORT_ERROR" }
  | { type: "SHARED_SET_EXPORTING"; payload: boolean }
  | {
      type: "SHARED_SHOW_EXPORT_TOAST";
      payload: { message: string; kind: "success" | "error" };
    }
  | { type: "SHARED_HIDE_EXPORT_TOAST" }
  | { type: "SHARED_TOGGLE_COLUMN_VISIBILITY"; payload: string }
  | {
      type: "SHARED_RESET_COLUMN_VISIBILITY";
      /** Pass the table's DEFAULT_VISIBLE_COLUMNS constant. */
      payload: Record<string, boolean>;
    }
  | { type: "SHARED_SET_FETCH_ERROR"; payload: string | null }
  | { type: "SHARED_SET_DELETING"; payload: boolean }
  | {
      type: "SHARED_UPDATE_ROW_STATUS";
      payload: { id: string; status: string; message?: string };
      sortFn?: (a: BaseTableRow, b: BaseTableRow) => number;
    };
