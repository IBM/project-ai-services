import { useReducer, useCallback, useRef, useEffect } from "react";
import axios from "axios";
import ConnectorDetailsPanel from "@/components/ConnectorDetailsPanel";
import {
  DataTable,
  Table,
  TableHead,
  TableRow,
  TableHeader,
  TableBody,
  TableCell,
  TableContainer,
  Pagination,
  Button,
  Grid,
  Column,
  DataTableSkeleton,
} from "@carbon/react";
import { Add } from "@carbon/icons-react";
import type { Dispatch } from "react";
import type { AppAction, DataSourceConnectorRow } from "./types";
import {
  ACTION_TYPES,
  DEFAULT_VISIBLE_COLUMNS,
  HEADERS,
  INITIAL_STATE,
  appReducer,
} from "./types";
import { CELL_RENDERERS } from "./CellRenderers";
import type { SharedTableAction } from "@/components/Table/types";
import TableToolbarActions from "@/components/Table/components/TableToolbarActions";
import ExportModal from "@/components/Table/components/ExportModal";
import DeleteConfirmNameModal from "@/components/DeleteConfirmNameModal";
import TableToasts from "@/components/Table/components/TableToasts";
import TableEmptyStates from "@/components/Table/components/TableEmptyStates";
import { useAutoRefresh } from "@/components/Table/hooks/useAutoRefresh";
import { useCSVExport } from "@/components/Table/hooks/useCSVExport";
import { useExportToastAutoDismiss } from "@/components/Table/hooks/useExportToastAutoDismiss";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import { getVisibleHeaders } from "@/components/Table/utils/tableUtils";
import {
  fetchDataSourceConnectors,
  fetchAllDataSourceConnectors,
  transformConnectorToRow,
  fetchConnectorTypes,
  fetchConnectorParams,
  deleteDataSourceConnector,
} from "@/api/connectors.api";
import { useConnectorsStore } from "@/store/connectors.store";
import styles from "./DataSourceConnectorsTable.module.scss";

interface RenderCellProps {
  header: string;
  value: unknown;
  rowId: string;
  dispatch: Dispatch<AppAction | SharedTableAction>;
  cellKey: string;
  cellProps: Record<string, unknown>;
  rowData?: DataSourceConnectorRow;
}

const renderCell = ({
  header,
  value,
  rowId,
  dispatch,
  cellKey,
  cellProps,
  rowData,
}: RenderCellProps) => {
  const CellRenderer = CELL_RENDERERS[header];

  return (
    <TableCell key={cellKey} {...cellProps}>
      {CellRenderer ? (
        <CellRenderer
          value={value}
          rowId={rowId}
          dispatch={dispatch}
          rowData={rowData}
        />
      ) : (
        String(value ?? "")
      )}
    </TableCell>
  );
};

export interface DataSourceConnectorsTableProps {
  onAdd?: () => void;
  refreshTrigger?: number;
}

const DataSourceConnectorsTable = ({
  onAdd,
  refreshTrigger,
}: DataSourceConnectorsTableProps) => {
  const [state, dispatch] = useReducer(appReducer, INITIAL_STATE);

  // Connector catalog prefetch — read store actions once, stable references
  const {
    isConnectorTypesStale,
    setConnectorTypes,
    setConnectorTypesLoading,
    setConnectorTypesError,
    isParamsStale,
    setParams,
    setParamsLoading,
    setParamsError,
  } = useConnectorsStore();

  const pageRef = useRef(INITIAL_STATE.page);
  const pageSizeRef = useRef(INITIAL_STATE.pageSize);
  pageRef.current = state.page;
  pageSizeRef.current = state.pageSize;

  const debouncedSearch = useDebouncedValue(state.search.trim(), 400);
  const debouncedSearchRef = useRef(debouncedSearch);
  debouncedSearchRef.current = debouncedSearch;

  const abortControllerRef = useRef<AbortController | null>(null);
  // Flips to true after the very first successful fetch. Used by showSkeleton
  // so that all subsequent loads use the dimming overlay instead of the full skeleton.
  const hasEverLoadedRef = useRef(false);

  const loadConnectors = useCallback(
    async (
      page = pageRef.current,
      pageSize = pageSizeRef.current,
      search = debouncedSearchRef.current,
    ) => {
      // Cancel previous pending requests
      if (abortControllerRef.current) {
        abortControllerRef.current.abort();
      }
      const controller = new AbortController();
      abortControllerRef.current = controller;

      dispatch({ type: "SHARED_SET_LOADING", payload: true });
      dispatch({ type: "SHARED_SET_FETCH_ERROR", payload: null });

      try {
        const response = await fetchDataSourceConnectors(
          page,
          pageSize,
          undefined,
          search,
          { signal: controller.signal },
        );
        const rows = response.data.map(transformConnectorToRow);

        // Guard: if the deleted item was the last one on a non-first page,
        // the API returns an empty page. Correct back to the last valid page
        // and re-fetch — same pattern used in DigitalAssistants.
        const totalPages = response.pagination?.total_pages ?? 1;
        if (page > totalPages && totalPages >= 1) {
          pageRef.current = totalPages;
          dispatch({ type: "SHARED_SET_PAGE", payload: totalPages });
          void loadConnectors(totalPages, pageSize, search);
          return;
        }

        hasEverLoadedRef.current = true;
        dispatch({
          type: ACTION_TYPES.FETCH_CONNECTORS_SUCCESS,
          payload: { rows, pagination: response.pagination },
        });
      } catch (error) {
        if (
          controller.signal.aborted ||
          (error instanceof Error && error.name === "AbortError") ||
          axios.isCancel(error)
        ) {
          return;
        }

        const errorMessage =
          error instanceof Error
            ? error.message
            : "Failed to load data source connectors";
        dispatch({ type: "SHARED_SET_LOADING", payload: false });
        dispatch({ type: "SHARED_SET_FETCH_ERROR", payload: errorMessage });
      }
    },
    [],
  );

  const isFirstMount = useRef(true);

  // Trigger search on debounced term changes (resetting page to 1)
  useEffect(() => {
    if (isFirstMount.current) {
      isFirstMount.current = false;
      return;
    }

    pageRef.current = 1;
    dispatch({ type: "SHARED_SET_PAGE", payload: 1 });
    void loadConnectors(1, pageSizeRef.current, debouncedSearch);
  }, [debouncedSearch, loadConnectors]);

  // Cleanup on unmount
  useEffect(() => {
    return () => {
      if (abortControllerRef.current) {
        abortControllerRef.current.abort();
      }
    };
  }, []);

  // Background prefetch — fires once after the first fetch completes (even if empty).
  useEffect(() => {
    // Skip if cache is still fresh
    if (!isConnectorTypesStale()) return;

    setConnectorTypesLoading(true);

    fetchConnectorTypes()
      .then((types) => {
        setConnectorTypes(types);

        // Prefetch params for each provider in parallel — skip any still fresh
        types.forEach((type) => {
          if (!isParamsStale(type.provider.id)) return;
          setParamsLoading(type.provider.id, true);
          fetchConnectorParams(type.provider.id)
            .then((schema) => setParams(type.provider.id, schema))
            .catch(() =>
              setParamsError(type.provider.id, "Failed to load params"),
            );
        });
      })
      .catch(() => setConnectorTypesError("Failed to load connector types"));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleDelete = async () => {
    if (!state.selectedRowId) {
      dispatch({
        type: "SHARED_SHOW_ERROR",
        payload: { message: "No data source selected for removal" },
      });
      return;
    }

    dispatch({ type: "SHARED_SET_DELETING", payload: true });

    try {
      await deleteDataSourceConnector(state.selectedRowId);
      dispatch({ type: "SHARED_CLOSE_DELETE_DIALOG" });
      await loadConnectors();
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : "Failed to remove data source";
      const name =
        state.rowsData.find((r) => r.id === state.selectedRowId)?.name ?? "";
      dispatch({
        type: "SHARED_SHOW_ERROR",
        payload: { message: msg, rowName: name },
      });
    } finally {
      dispatch({ type: "SHARED_SET_DELETING", payload: false });
    }
  };

  // Mount fetch + 2-minute auto-refresh.
  useAutoRefresh({
    fetchFn: loadConnectors,
    hasData: true,
    isPaused: state.isDeleteDialogOpen || state.isDeleting,
    refreshTrigger,
  });

  // Auto-dismiss success export toast after 5 seconds
  useExportToastAutoDismiss({
    exportToastOpen: state.exportToastOpen,
    exportToastKind: state.exportToastKind,
    onDismiss: () => dispatch({ type: "SHARED_HIDE_EXPORT_TOAST" }),
  });

  const { downloadCSV } = useCSVExport<Record<string, unknown>>({
    csvFileName: state.csvFileName,
    totalItems: state.totalItems,
    search: state.search,
    visibleColumns: state.visibleColumns,
    headers: HEADERS,
    serverSideSearch: true,
    fetchAllRows: async () => {
      // Use state.search.trim() so the export
      // always reflects what the user sees in the search box
      const allData = await fetchAllDataSourceConnectors({
        search: state.search.trim(),
      });
      return allData.map(transformConnectorToRow) as unknown as Record<
        string,
        unknown
      >[];
    },
    dispatch,
  });

  const noData =
    state.rowsData.length === 0 &&
    !state.isLoading &&
    !state.fetchError &&
    !debouncedSearch;
  const noSearchResults =
    state.rowsData.length === 0 &&
    !state.isLoading &&
    !state.fetchError &&
    !!debouncedSearch;

  const visibleHeaders = getVisibleHeaders(HEADERS, state.visibleColumns);

  const selectedRow = state.rowsData.find((r) => r.id === state.selectedRowId);
  // Keep the last selected name so the modal text doesn't blank out while it closes
  const selectedNameSnapshot = useRef("");
  if (selectedRow) selectedNameSnapshot.current = selectedRow.name;
  const selectedItemName = selectedRow?.name ?? selectedNameSnapshot.current;

  // Show the full skeleton only on the very first load
  const showSkeleton = state.isLoading && !hasEverLoadedRef.current;

  return (
    <>
      {/* Connector details panel */}
      <ConnectorDetailsPanel
        open={state.isDetailsPanelOpen}
        connectorId={state.selectedConnectorId}
        mode={state.detailsPanelMode}
        onClose={() => dispatch({ type: ACTION_TYPES.CLOSE_DETAILS_PANEL })}
      />

      {/* Toasts — rendered outside the grid to stay fixed-position */}
      <TableToasts
        toastOpen={state.toastOpen}
        deleteErrorRowName={state.deleteErrorRowName}
        deleteErrorMessage={state.deleteErrorMessage}
        entityLabel="data source connector"
        onDeleteErrorClose={() => dispatch({ type: "SHARED_HIDE_ERROR" })}
        onDeleteErrorRetry={() => dispatch({ type: "SHARED_RETRY_DELETE" })}
        exportToastOpen={state.exportToastOpen}
        exportToastKind={state.exportToastKind}
        exportToastMessage={state.exportToastMessage}
        onExportToastClose={() =>
          dispatch({ type: "SHARED_HIDE_EXPORT_TOAST" })
        }
      />

      <div className={styles.tableContent}>
        <Grid fullWidth>
          <Column lg={16} md={8} sm={4} className={styles.tableColumn}>
            {showSkeleton ? (
              <DataTableSkeleton
                headers={HEADERS}
                rowCount={state.pageSize}
                columnCount={HEADERS.length}
              />
            ) : (
              <DataTable
                rows={state.rowsData}
                headers={visibleHeaders}
                size="lg"
              >
                {({
                  rows,
                  headers,
                  getHeaderProps,
                  getRowProps,
                  getCellProps,
                  getTableProps,
                }) => (
                  <>
                    <TableContainer>
                      <TableToolbarActions
                        search={state.search}
                        headers={HEADERS}
                        visibleColumns={state.visibleColumns}
                        onSearchChange={(value) =>
                          dispatch({
                            type: "SHARED_SET_SEARCH",
                            payload: value,
                          })
                        }
                        onRefresh={() => loadConnectors()}
                        onExport={() =>
                          dispatch({ type: "SHARED_OPEN_EXPORT_DIALOG" })
                        }
                        onToggleColumn={(key) =>
                          dispatch({
                            type: "SHARED_TOGGLE_COLUMN_VISIBILITY",
                            payload: key,
                          })
                        }
                        onResetColumns={() =>
                          dispatch({
                            type: "SHARED_RESET_COLUMN_VISIBILITY",
                            payload: DEFAULT_VISIBLE_COLUMNS,
                          })
                        }
                      >
                        <Button
                          kind="primary"
                          size="lg"
                          renderIcon={Add}
                          onClick={onAdd}
                        >
                          Add
                        </Button>
                      </TableToolbarActions>

                      <Table
                        className={
                          state.isLoading ? styles.loadingTable : undefined
                        }
                        {...getTableProps()}
                      >
                        <TableHead>
                          <TableRow>
                            {headers.map((header) => {
                              const { key, ...rest } = getHeaderProps({
                                header,
                              });
                              return (
                                <TableHeader key={key} {...rest}>
                                  {header.header}
                                </TableHeader>
                              );
                            })}
                          </TableRow>
                        </TableHead>

                        {!state.fetchError && !noData && !noSearchResults && (
                          <TableBody>
                            {rows.map((row) => {
                              const { key: rowKey, ...rowProps } = getRowProps({
                                row,
                              });
                              const originalRow = state.rowsData.find(
                                (r) => r.id === row.id,
                              );

                              return (
                                <TableRow key={rowKey} {...rowProps}>
                                  {row.cells.map((cell) => {
                                    const { key: cellKey, ...cellProps } =
                                      getCellProps({ cell });

                                    return renderCell({
                                      header: cell.info.header,
                                      value: cell.value,
                                      rowId: row.id as string,
                                      dispatch,
                                      cellKey,
                                      cellProps,
                                      rowData: originalRow,
                                    });
                                  })}
                                </TableRow>
                              );
                            })}
                          </TableBody>
                        )}
                      </Table>

                      <TableEmptyStates
                        fetchError={state.fetchError}
                        noData={noData}
                        noSearchResults={noSearchResults}
                        entityName="data source connector"
                        className={styles.noDataContent}
                      />
                    </TableContainer>

                    {/* Show pagination only when there is more than one page */}
                    {!state.isLoading &&
                      state.totalItems > state.pageSize &&
                      state.rowsData.length > 0 && (
                        <Pagination
                          page={state.page}
                          pageSize={state.pageSize}
                          pageSizes={[20, 30, 50]}
                          totalItems={state.totalItems}
                          onChange={({ page, pageSize }) => {
                            pageRef.current = page;
                            pageSizeRef.current = pageSize;
                            dispatch({
                              type: "SHARED_SET_PAGE",
                              payload: page,
                            });
                            dispatch({
                              type: "SHARED_SET_PAGE_SIZE",
                              payload: pageSize,
                            });
                            void loadConnectors(page, pageSize);
                          }}
                        />
                      )}
                  </>
                )}
              </DataTable>
            )}

            {/* Remove data source modal */}
            <DeleteConfirmNameModal
              isOpen={state.isDeleteDialogOpen}
              isDeleting={state.isDeleting}
              itemName={selectedItemName}
              modalHeading="Remove data source"
              primaryButtonLabel="Remove"
              primaryButtonLoadingLabel="Removing..."
              showInfoNotification
              warningText="Removing this data source will stop future syncing and ingestion, permanently delete indexed data from each connected vector store."
              confirmValue={state.confirmValue}
              onConfirmValueChange={(value) =>
                dispatch({
                  type: "SHARED_SET_CONFIRM_VALUE",
                  payload: value,
                })
              }
              onConfirm={() => void handleDelete()}
              onClose={() => dispatch({ type: "SHARED_CLOSE_DELETE_DIALOG" })}
            />

            {/* Export modal */}
            <ExportModal
              isOpen={state.isExportDialogOpen}
              isExporting={state.isExporting}
              csvFileName={state.csvFileName}
              exportErrorMessage={state.exportErrorMessage}
              onConfirm={downloadCSV}
              onClose={() => dispatch({ type: "SHARED_CLOSE_EXPORT_DIALOG" })}
              onFileNameChange={(value) =>
                dispatch({
                  type: "SHARED_SET_CSV_FILENAME",
                  payload: value,
                })
              }
              onClearError={() =>
                dispatch({ type: "SHARED_CLEAR_EXPORT_ERROR" })
              }
            />
          </Column>
        </Grid>
      </div>
    </>
  );
};

export default DataSourceConnectorsTable;
