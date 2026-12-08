import { useReducer, useCallback, useRef, useState, useEffect } from "react";
import axios from "axios";
import {
  DataTable,
  DataTableSkeleton,
  Table,
  TableHead,
  TableRow,
  TableHeader,
  TableBody,
  TableCell,
  TableContainer,
  Pagination,
  Grid,
  Column,
  Button,
} from "@carbon/react";
import { Deploy } from "@carbon/icons-react";
import type { Dispatch } from "react";
import type { ModelDeploymentRow } from "./types";
import {
  ACTION_TYPES,
  DEFAULT_VISIBLE_COLUMNS,
  HEADERS,
  INITIAL_STATE,
  appReducer,
} from "./types";
import type { AppAction } from "./types";
import type { SharedTableAction } from "@/components/Table/types";
import type { ModelApplication } from "@/types/api.types";
import { DEPLOYMENT_STATUS } from "@/constants";
import { CELL_RENDERERS } from "./CellRenderers";
import TableToolbarActions from "@/components/Table/components/TableToolbarActions";
import ExportModal from "@/components/Table/components/ExportModal";
import TableToasts from "@/components/Table/components/TableToasts";
import TableEmptyStates from "@/components/Table/components/TableEmptyStates";
import { useAutoRefresh } from "@/components/Table/hooks/useAutoRefresh";
import { useCSVExport } from "@/components/Table/hooks/useCSVExport";
import { useExportToastAutoDismiss } from "@/components/Table/hooks/useExportToastAutoDismiss";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import { getVisibleHeaders } from "@/components/Table/utils/tableUtils";
import DeleteConfirmNameModal from "@/components/DeleteConfirmNameModal";
import CannotDeleteModelModal from "./CannotDeleteModelModal";
import FilterPanel from "@/components/FilterPanel";
import type { FilterOption } from "@/components/FilterPanel";
import {
  fetchModelsPage,
  fetchAllModels,
  fetchModelDeployment,
  transformModelDeploymentToRow,
  deleteModel,
  isModelInUseError,
} from "@/api/models.api";
import styles from "./ModelsTable.module.scss";

const toggleValue = (list: string[], value: string) =>
  list.includes(value) ? list.filter((v) => v !== value) : [...list, value];

// Width class (min/max wrap breakpoints) per column, keyed by header id so hiding columns doesn't shift widths
const COLUMN_CLASS_NAMES: Record<string, string> = {
  name: styles.nameColumn,
  status: styles.statusColumn,
  componentType: styles.typeColumn,
  model: styles.modelColumn,
  backend: styles.backendColumn,
  workerResource: styles.locationColumn,
  createdAt: styles.createdColumn,
  servicesCount: styles.servicesColumn,
  messages: styles.messagesColumn,
  actions: styles.actionsColumn,
};

const getColumnClassName = (header: string) => COLUMN_CLASS_NAMES[header];

// ─── Generic cell renderer wrapper ───────────────────────────────────────────

interface RenderCellProps {
  header: string;
  value: unknown;
  rowId: string;
  dispatch: Dispatch<AppAction | SharedTableAction>;
  cellKey: string;
  cellProps: Record<string, unknown>;
  rowData: ModelDeploymentRow;
  onRowClick?: (row: ModelDeploymentRow) => void;
  onDeleteClick?: (id: string) => void;
}

const renderCell = ({
  header,
  value,
  rowId,
  dispatch,
  cellKey,
  cellProps,
  rowData,
  onRowClick,
  onDeleteClick,
}: RenderCellProps) => {
  const CellRenderer = CELL_RENDERERS[header];

  return (
    <TableCell
      key={cellKey}
      {...cellProps}
      className={getColumnClassName(header)}
    >
      {CellRenderer ? (
        <CellRenderer
          value={value}
          rowId={rowId}
          dispatch={dispatch}
          rowData={rowData}
          onRowClick={header === "name" ? onRowClick : undefined}
          onDeleteClick={header === "actions" ? onDeleteClick : undefined}
        />
      ) : (
        String(value ?? "")
      )}
    </TableCell>
  );
};

// ─── Component props ──────────────────────────────────────────────────────────

export interface ModelsTableProps {
  onDeploy?: () => void;
  refreshTrigger?: number;
  onRowClick?: (row: ModelDeploymentRow) => void;
}

// ─── Component ────────────────────────────────────────────────────────────────

const ModelsTable = ({
  onDeploy,
  refreshTrigger,
  onRowClick,
}: ModelsTableProps) => {
  const [state, dispatch] = useReducer(appReducer, INITIAL_STATE);

  // Services using the model being deleted, resolved from a fresh detail fetch when
  // delete is requested. Deliberately not cleared on close so the "Cannot delete"
  // modal can finish its close animation.
  const [blockedByApplications, setBlockedByApplications] = useState<
    ModelApplication[]
  >([]);
  // Why that fetch failed, shown in the "Cannot delete" modal; null when it worked
  const [deleteCheckError, setDeleteCheckError] = useState<string | null>(null);
  // Selects the "Cannot delete" modal over the confirm modal. Predicted from the row's
  // servicesCount on click (so the right skeleton shows) and corrected by the fetch.
  const [isBlocked, setIsBlocked] = useState(false);
  // True while that fetch is in flight; the selected modal shows a skeleton meanwhile
  const [isCheckingDelete, setIsCheckingDelete] = useState(false);
  // Identifies the latest delete click so a slow, older response can't overwrite it
  const deleteCheckIdRef = useRef(0);

  const pageRef = useRef(INITIAL_STATE.page);
  const pageSizeRef = useRef(INITIAL_STATE.pageSize);
  const selectedProvidersRef = useRef(INITIAL_STATE.selectedProviders);
  const selectedModelsRef = useRef(INITIAL_STATE.selectedModels);
  pageRef.current = state.page;
  pageSizeRef.current = state.pageSize;
  selectedProvidersRef.current = state.selectedProviders;
  selectedModelsRef.current = state.selectedModels;

  const debouncedSearch = useDebouncedValue(state.search.trim(), 400);
  const debouncedSearchRef = useRef(debouncedSearch);
  debouncedSearchRef.current = debouncedSearch;

  // Filter panel — distinct backends and models derived from all models
  const [backendOptions, setBackendOptions] = useState<FilterOption[]>([]);
  const [modelOptions, setModelOptions] = useState<FilterOption[]>([]);
  const [isFilterPanelOpen, setIsFilterPanelOpen] = useState(false);

  // hasTransitionalRow activates the additional 5-second poll whenever any
  // row is in a transitional state.
  const hasTransitionalRow = state.rowsData.some(
    (row) =>
      row.status === DEPLOYMENT_STATUS.DEPLOYING ||
      row.status === DEPLOYMENT_STATUS.DELETING ||
      row.status === DEPLOYMENT_STATUS.INITIALIZING ||
      row.status === DEPLOYMENT_STATUS.DOWNLOADING,
  );
  const hasTransitionalRowRef = useRef(hasTransitionalRow);
  hasTransitionalRowRef.current = hasTransitionalRow;

  // Flips to true after the first successful fetch. Later loads dim the table
  // instead of showing the full skeleton.
  const hasEverLoadedRef = useRef(false);

  //A newer fetch aborts the previous one so a slow,
  // older response can never overwrite newer rows.
  const abortControllerRef = useRef<AbortController | null>(null);
  const filterOptionsAbortRef = useRef<AbortController | null>(null);

  // ─── Data fetching ──────────────────────────────────────────────────────────

  // `silent` skips the loading state; only background refreshes set it.
  const fetchModels = useCallback(
    async (
      page = pageRef.current,
      pageSize = pageSizeRef.current,
      providerIds = selectedProvidersRef.current,
      models = selectedModelsRef.current,
      search = debouncedSearchRef.current,
      options?: { silent?: boolean },
    ) => {
      const silent = options?.silent ?? false;

      abortControllerRef.current?.abort();
      const controller = new AbortController();
      abortControllerRef.current = controller;

      if (!silent) {
        dispatch({ type: "SHARED_SET_LOADING", payload: true });
      }
      dispatch({ type: "SHARED_SET_FETCH_ERROR", payload: null });

      try {
        const { data: rawData, pagination } = await fetchModelsPage(
          {
            page,
            pageSize,
            providerIds,
            models,
            search,
          },
          { signal: controller.signal },
        );

        const totalItems = pagination?.total_items ?? rawData.length;
        const totalPages = pagination?.total_pages ?? 1;

        // If current page is beyond total_pages, jump back to last valid page
        if (page > totalPages && totalPages >= 1) {
          pageRef.current = totalPages;
          dispatch({ type: "SHARED_SET_PAGE", payload: totalPages });
          void fetchModels(totalPages, pageSize, providerIds, models, search, {
            silent,
          });
          return;
        }

        hasEverLoadedRef.current = true;
        dispatch({
          type: ACTION_TYPES.FETCH_MODELS_SUCCESS,
          payload: {
            rows: rawData.map(transformModelDeploymentToRow),
            total: totalItems,
          },
        });
      } catch (error) {
        // The axios interceptor wraps cancellations in a generic Error, so
        // check the signal itself to ignore superseded requests.
        if (
          controller.signal.aborted ||
          (error instanceof Error && error.name === "AbortError") ||
          axios.isCancel(error)
        ) {
          return;
        }

        const errorMessage =
          error instanceof Error ? error.message : "Failed to fetch models";
        dispatch({ type: "SHARED_SET_LOADING", payload: false });
        dispatch({ type: "SHARED_SET_FETCH_ERROR", payload: errorMessage });
      }
    },
    [],
  );

  // ─── Delete handlers ────────────────────────────────────────────────────────

  // Row count can be stale, so open the dialog right away with the skeleton matching
  // the row's count, then fetch the live list of connected services to confirm it.
  // The modal only swaps when the count was stale. If the fetch fails, the modal chosen
  // from the row's count stays; the "Cannot delete" modal then shows the error, and
  // the confirm dialog relies on the backend rejecting in-use deletes with 409.
  const handleDeleteClick = async (id: string) => {
    const checkId = ++deleteCheckIdRef.current;
    const predictedBlocked =
      (state.rowsData.find((r) => r.id === id)?.servicesCount ?? 0) > 0;
    setBlockedByApplications([]);
    setDeleteCheckError(null);
    setIsBlocked(predictedBlocked);
    setIsCheckingDelete(true);
    dispatch({ type: "SHARED_OPEN_DELETE_DIALOG", payload: id });

    let applications: ModelApplication[] | null = null;
    let checkError: string | null = null;
    try {
      const detail = await fetchModelDeployment(id);
      applications = detail.applications ?? [];
    } catch (err) {
      checkError =
        err instanceof Error ? err.message : "Failed to load the services";
    }

    if (checkId !== deleteCheckIdRef.current) return;
    if (applications) {
      setBlockedByApplications(applications);
      setIsBlocked(applications.length > 0);
    } else {
      setDeleteCheckError(checkError);
    }
    setIsCheckingDelete(false);
  };

  const handleDelete = async () => {
    if (!state.selectedRowId) {
      dispatch({
        type: "SHARED_SHOW_ERROR",
        payload: { message: "No model selected for deletion" },
      });
      return;
    }

    dispatch({ type: "SHARED_SET_DELETING", payload: true });

    try {
      await deleteModel(state.selectedRowId);
      dispatch({ type: "SHARED_CLOSE_DELETE_DIALOG" });
      await fetchModels();
    } catch (err) {
      // A service was attached after the dialog opened; show it instead of a retryable error
      if (isModelInUseError(err)) {
        try {
          const detail = await fetchModelDeployment(state.selectedRowId);
          if (detail.applications && detail.applications.length > 0) {
            setBlockedByApplications(detail.applications);
            setDeleteCheckError(null);
            setIsBlocked(true);
            return;
          }
        } catch {
          // Fall through to the generic error toast
        }
      }
      const msg =
        err instanceof Error ? err.message : "Failed deleting model deployment";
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

  // ─── Filters ────────────────────────────────────────────────────────────────

  const applyFilters = useCallback(
    (providers: string[], models: string[]) => {
      dispatch({
        type: ACTION_TYPES.SET_FILTERS,
        payload: { providers, models },
      });
      pageRef.current = 1;
      selectedProvidersRef.current = providers;
      selectedModelsRef.current = models;
      void fetchModels(1, pageSizeRef.current, providers, models);
    },
    [fetchModels],
  );

  const loadFilterOptions = useCallback(async () => {
    filterOptionsAbortRef.current?.abort();
    const controller = new AbortController();
    filterOptionsAbortRef.current = controller;

    try {
      const allModels = await fetchAllModels(undefined, undefined, undefined, {
        signal: controller.signal,
      });
      if (controller.signal.aborted) return;

      const backends = new Map<string, string>();
      const models = new Set<string>();
      allModels.forEach((m) => {
        backends.set(m.provider.id, m.provider.name);
        models.add(m.model);
      });
      setBackendOptions(
        [...backends].map(([id, name]) => ({ id, label: name })),
      );
      setModelOptions([...models].map((name) => ({ id: name })));

      // Drop selections that no longer exist (e.g. the last model of a
      // selected backend was deleted) so no hidden filter stays active.
      const providers = selectedProvidersRef.current.filter((id) =>
        backends.has(id),
      );
      const selectedModels = selectedModelsRef.current.filter((name) =>
        models.has(name),
      );
      if (
        providers.length !== selectedProvidersRef.current.length ||
        selectedModels.length !== selectedModelsRef.current.length
      ) {
        applyFilters(providers, selectedModels);
      }
    } catch {
      // Filter options are non-critical; keep previous lists and selections.
    }
  }, [applyFilters]);

  // Used by useAutoRefresh (mount, refreshTrigger, 2-min tick, 5-s poll).
  // Rows refresh silently while transitional; filter options are reloaded
  // except during the 5-s status poll, which cannot change the option set.
  const refreshModels = useCallback(async () => {
    const silent = hasTransitionalRowRef.current;
    const tasks: Promise<void>[] = [
      fetchModels(
        pageRef.current,
        pageSizeRef.current,
        selectedProvidersRef.current,
        selectedModelsRef.current,
        debouncedSearchRef.current,
        { silent },
      ),
    ];
    if (!silent) tasks.push(loadFilterOptions());
    await Promise.all(tasks);
  }, [fetchModels, loadFilterOptions]);

  // Re-fetch from page 1 whenever the debounced search term changes
  const isFirstMount = useRef(true);
  useEffect(() => {
    if (isFirstMount.current) {
      isFirstMount.current = false;
      return;
    }
    pageRef.current = 1;
    dispatch({ type: "SHARED_SET_PAGE", payload: 1 });
    void fetchModels(
      1,
      pageSizeRef.current,
      selectedProvidersRef.current,
      selectedModelsRef.current,
      debouncedSearch,
    );
  }, [debouncedSearch, fetchModels]);

  // Abort any in-flight requests on unmount
  useEffect(() => {
    const abortController = abortControllerRef;
    const filterAbortController = filterOptionsAbortRef;
    return () => {
      abortController.current?.abort();
      filterAbortController.current?.abort();
    };
  }, []);

  // Once transitional rows settle (e.g. a deploy finished), pick up any new
  // models/backends, since the poll skipped the options reload.
  const prevHasTransitionalRef = useRef(hasTransitionalRow);
  useEffect(() => {
    if (prevHasTransitionalRef.current && !hasTransitionalRow) {
      void loadFilterOptions();
    }
    prevHasTransitionalRef.current = hasTransitionalRow;
  }, [hasTransitionalRow, loadFilterOptions]);

  // ─── Auto-refresh ───────────────────────────────────────────────────────────

  // hasData is always true so auto-refresh keeps running when filters match nothing.
  useAutoRefresh({
    fetchFn: refreshModels,
    hasData: true,
    isPaused: state.isDeleteDialogOpen || state.isDeleting,
    refreshTrigger,
    hasTransitionalRow,
  });

  // ─── Export toast auto-dismiss ──────────────────────────────────────────────

  useExportToastAutoDismiss({
    exportToastOpen: state.exportToastOpen,
    exportToastKind: state.exportToastKind,
    onDismiss: () => dispatch({ type: "SHARED_HIDE_EXPORT_TOAST" }),
  });

  // ─── CSV export ─────────────────────────────────────────────────────────────

  const { downloadCSV } = useCSVExport<Record<string, unknown>>({
    csvFileName: state.csvFileName,
    totalItems: state.totalItems,
    search: state.search,
    visibleColumns: state.visibleColumns,
    headers: HEADERS,
    serverSideSearch: true,
    fetchAllRows: async () => {
      // Use state.search.trim() (the immediate input value) so the export
      // always reflects what the user sees in the search box
      const allData = await fetchAllModels(
        state.selectedProviders,
        state.selectedModels,
        state.search.trim(),
      );
      return allData.map(transformModelDeploymentToRow) as unknown as Record<
        string,
        unknown
      >[];
    },
    dispatch,
  });

  // ─── Derived state ──────────────────────────────────────────────────────────

  const hasActiveFilters =
    state.selectedProviders.length > 0 || state.selectedModels.length > 0;

  const noRows =
    !state.isLoading && state.rowsData.length === 0 && !state.fetchError;
  const noModels = noRows && !hasActiveFilters && !debouncedSearch;
  const noFilterResults = noRows && (hasActiveFilters || !!debouncedSearch);

  const visibleHeaders = getVisibleHeaders(HEADERS, state.visibleColumns);

  // Full skeleton only on the very first load
  const showSkeleton = state.isLoading && !hasEverLoadedRef.current;

  const selectedRow = state.rowsData.find((r) => r.id === state.selectedRowId);
  // Keep the last selected name so the modal label doesn't blank out while it closes
  const selectedNameSnapshot = useRef("");
  if (selectedRow) selectedNameSnapshot.current = selectedRow.name;
  const selectedItemName = selectedRow?.name ?? selectedNameSnapshot.current;
  const deleteWarningText =
    selectedRow?.deploymentType === "remote"
      ? "Deleting this model deployment removes its registration from the catalog and cannot be undone. The remote model itself is not affected."
      : "Deleting a model deployment permanently removes all associated components, including runtime metadata and configurations, and cannot be undone.";

  // ─── Render ─────────────────────────────────────────────────────────────────

  return (
    <>
      <TableToasts
        toastOpen={state.toastOpen}
        deleteErrorRowName={state.deleteErrorRowName}
        deleteErrorMessage={state.deleteErrorMessage}
        entityLabel="model deployment"
        onDeleteErrorClose={() => dispatch({ type: "SHARED_HIDE_ERROR" })}
        onDeleteErrorRetry={() => {
          const currentRowId = state.selectedRowId;
          dispatch({ type: "SHARED_HIDE_ERROR" });
          // Skip if the row no longer exists; the dialog could never be confirmed
          if (
            currentRowId &&
            state.rowsData.some((r) => r.id === currentRowId)
          ) {
            void handleDeleteClick(currentRowId);
          }
        }}
        exportToastOpen={state.exportToastOpen}
        exportToastKind={state.exportToastKind}
        exportToastMessage={state.exportToastMessage}
        onExportToastClose={() =>
          dispatch({ type: "SHARED_HIDE_EXPORT_TOAST" })
        }
      />

      <div className={styles.tableContent}>
        {isFilterPanelOpen && (
          <FilterPanel
            title="Filters"
            ariaLabel="Model filters"
            onClose={() => setIsFilterPanelOpen(false)}
            groups={[
              {
                id: "model",
                title: "Model",
                options: modelOptions,
                selected: state.selectedModels,
                onToggle: (id) =>
                  applyFilters(
                    state.selectedProviders,
                    toggleValue(state.selectedModels, id),
                  ),
              },
              {
                id: "backend",
                title: "Backend",
                options: backendOptions,
                selected: state.selectedProviders,
                onToggle: (id) =>
                  applyFilters(
                    toggleValue(state.selectedProviders, id),
                    state.selectedModels,
                  ),
              },
            ]}
            onReset={() => applyFilters([], [])}
          />
        )}
        <Grid fullWidth className={styles.tableGrid}>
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
                        onRefresh={() => {
                          void fetchModels();
                          void loadFilterOptions();
                        }}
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
                        filterLabel="Filter"
                        onFilterToggle={() =>
                          setIsFilterPanelOpen((open) => !open)
                        }
                        isFilterOpen={isFilterPanelOpen}
                      >
                        <Button
                          kind="primary"
                          size="lg"
                          renderIcon={Deploy}
                          onClick={onDeploy}
                        >
                          Deploy
                        </Button>
                      </TableToolbarActions>

                      <Table
                        className={
                          state.isLoading ? styles.loadingTable : undefined
                        }
                        {...getTableProps()}
                        aria-label="Model deployments"
                      >
                        <TableHead>
                          <TableRow>
                            {headers.map((header) => {
                              const { key, ...rest } = getHeaderProps({
                                header,
                              });
                              return (
                                <TableHeader
                                  key={key}
                                  {...rest}
                                  className={getColumnClassName(header.key)}
                                >
                                  {header.header}
                                </TableHeader>
                              );
                            })}
                          </TableRow>
                        </TableHead>

                        {!state.fetchError && !noModels && (
                          <TableBody>
                            {rows.map((row) => {
                              const { key: rowKey, ...rowProps } = getRowProps({
                                row,
                              });

                              const rowData = state.rowsData.find(
                                (r) => r.id === row.id,
                              ) as ModelDeploymentRow;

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
                                      rowData,
                                      onRowClick,
                                      onDeleteClick: handleDeleteClick,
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
                        noData={noModels}
                        noSearchResults={noFilterResults}
                        entityName="model deployment"
                        className={styles.noDataContent}
                      />
                    </TableContainer>

                    {state.totalItems > state.pageSize &&
                      state.rowsData.length > 0 && (
                        <Pagination
                          className={
                            state.isLoading ? styles.loadingTable : undefined
                          }
                          disabled={state.isLoading}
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
                            void fetchModels(page, pageSize);
                          }}
                        />
                      )}
                  </>
                )}
              </DataTable>
            )}

            {/* Both stay mounted so each can play its close animation */}
            <CannotDeleteModelModal
              isOpen={state.isDeleteDialogOpen && isBlocked}
              isLoading={isCheckingDelete}
              applications={blockedByApplications}
              loadError={deleteCheckError}
              onClose={() => dispatch({ type: "SHARED_CLOSE_DELETE_DIALOG" })}
            />
            <DeleteConfirmNameModal
              isOpen={state.isDeleteDialogOpen && !isBlocked}
              isLoading={isCheckingDelete}
              isDeleting={state.isDeleting}
              itemName={selectedItemName}
              confirmValue={state.confirmValue}
              modalLabel={`Delete ${selectedItemName}`}
              modalHeading="Delete model"
              primaryButtonLabel="Delete"
              primaryButtonLoadingLabel="Deleting..."
              warningText={deleteWarningText}
              onConfirmValueChange={(value) =>
                dispatch({
                  type: "SHARED_SET_CONFIRM_VALUE",
                  payload: value,
                })
              }
              onConfirm={handleDelete}
              onClose={() => dispatch({ type: "SHARED_CLOSE_DELETE_DIALOG" })}
            />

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

export default ModelsTable;
