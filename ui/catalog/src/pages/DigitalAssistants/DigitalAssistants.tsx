import { Fragment, useReducer, useCallback, useRef, useEffect } from "react";
import axios from "axios";
import { api } from "@/api/axios";
import { APPLICATION_ENDPOINTS } from "@/constants/api-endpoints.constants";
import type { ApplicationDetailsApiResponse } from "@/types/api.types";
import { useDeployStore } from "@/store/deploy.store";
import { PageHeader } from "@carbon/ibm-products";
import {
  DataTable,
  Table,
  TableHead,
  TableRow,
  TableHeader,
  TableBody,
  TableCell,
  TableContainer,
  TableExpandHeader,
  TableExpandRow,
  Pagination,
  Button,
  Grid,
  Column,
  DataTableSkeleton,
  Tabs,
  TabList,
  Tab,
  TabPanels,
  TabPanel,
  ToastNotification,
} from "@carbon/react";
import { Deploy } from "@carbon/icons-react";
import styles from "./DigitalAssistants.module.scss";
import { DEPLOYMENT_STATUS, PAGE_TITLES, PAGE_SUBTITLES } from "@/constants";
import type { DigitalAssistantRow } from "./types";
import {
  ACTION_TYPES,
  DEFAULT_VISIBLE_COLUMNS,
  HEADERS,
  INITIAL_STATE,
  appReducer,
} from "./types";
import { CELL_RENDERERS, StatusCell } from "./CellRenderers";
import type { Dispatch } from "react";
import type { AppAction } from "./types";
import type { SharedTableAction } from "@/components/Table/types";
import { DeployFlow } from "@/components/DeployFlow/DigitalAssistant";
import {
  fetchApplications,
  fetchAllApplications,
  deleteApplication,
  transformApplicationToRow,
} from "@/api/applications.api";
import { AboutTab } from "./components/AboutTab";
import DeploymentDetails from "@/components/DeploymentDetails";
import TableToolbarActions from "@/components/Table/components/TableToolbarActions";
import DeleteConfirmNameModal from "@/components/DeleteConfirmNameModal/DeleteConfirmNameModal";
import ExportModal from "@/components/Table/components/ExportModal";
import TableToasts from "@/components/Table/components/TableToasts";
import TableEmptyStates from "@/components/Table/components/TableEmptyStates";
import { useAutoRefresh } from "@/components/Table/hooks/useAutoRefresh";
import { useCSVExport } from "@/components/Table/hooks/useCSVExport";
import { useExportToastAutoDismiss } from "@/components/Table/hooks/useExportToastAutoDismiss";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import { getVisibleHeaders } from "@/components/Table/utils/tableUtils";
import sharedStyles from "@/components/Table/table.shared.module.scss";

// Generic cell renderer wrapper
interface RenderCellProps {
  header: string;
  value: unknown;
  rowId: string;
  dispatch: Dispatch<AppAction | SharedTableAction>;
  cellKey: string;
  cellProps: Record<string, unknown>;
  rowData?: DigitalAssistantRow;
  onMenuOpen?: (rowId: string) => Promise<void>;
  onViewIntegration?: (rowId: string) => void;
  onLaunchEndpoint?: (rowId: string) => void;
}

const renderCell = ({
  header,
  value,
  rowId,
  dispatch,
  cellKey,
  cellProps,
  rowData,
  onMenuOpen,
  onViewIntegration,
  onLaunchEndpoint,
}: RenderCellProps) => {
  const CellRenderer = CELL_RENDERERS[header as keyof typeof CELL_RENDERERS];

  return (
    <TableCell key={cellKey} {...cellProps}>
      {CellRenderer ? (
        <CellRenderer
          value={value}
          rowId={rowId}
          dispatch={dispatch}
          rowData={rowData}
          onMenuOpen={onMenuOpen}
          onViewIntegration={onViewIntegration}
          onLaunchEndpoint={onLaunchEndpoint}
        />
      ) : (
        String(value || "")
      )}
    </TableCell>
  );
};

const DigitalAssistantsPage = () => {
  const [state, dispatch] = useReducer(appReducer, INITIAL_STATE);

  // Get architecture data from store for dynamic title, subtitle, and catalogId.
  const architectures = useDeployStore((state) => state.architectures);
  const selectedArchitectureId = useDeployStore(
    (state) => state.selectedArchitectureId,
  );

  // catalogId is the selected architecture's ID — already available in the store.
  const catalogId = selectedArchitectureId ?? undefined;

  // Find the selected architecture to get name and description
  const selectedArchitecture = architectures.find(
    (arch) => arch.id === selectedArchitectureId,
  );

  // Use architecture data or fallback to defaults
  const pageTitle =
    selectedArchitecture?.name || PAGE_TITLES.DIGITAL_ASSISTANTS;
  const pageSubtitle =
    selectedArchitecture?.description || PAGE_SUBTITLES.DIGITAL_ASSISTANTS;

  // Refs mirror state.page/pageSize and are updated inline on every render

  const pageRef = useRef(INITIAL_STATE.page);
  const pageSizeRef = useRef(INITIAL_STATE.pageSize);
  pageRef.current = state.page;
  pageSizeRef.current = state.pageSize;

  // hasTransitionalRow activates the additional 5-second poll whenever any
  // row is in a transitional state (Deploying / Deleting / Downloading).
  const hasTransitionalRow = state.rowsData.some(
    (row) =>
      row.status === DEPLOYMENT_STATUS.DEPLOYING ||
      row.status === DEPLOYMENT_STATUS.DELETING ||
      row.status === DEPLOYMENT_STATUS.DOWNLOADING,
  );
  const hasTransitionalRowRef = useRef(hasTransitionalRow);
  hasTransitionalRowRef.current = hasTransitionalRow;

  const debouncedSearch = useDebouncedValue(state.search.trim(), 400);
  const debouncedSearchRef = useRef(debouncedSearch);
  debouncedSearchRef.current = debouncedSearch;

  const abortControllerRef = useRef<AbortController | null>(null);
  // Flips to true after the very first successful fetch. Used by showSkeleton
  // so that all subsequent loads use the dimming overlay instead of the full skeleton.
  const hasEverLoadedRef = useRef(false);

  // `silent` skips the loading state; only background refreshes set it
  const loadApplications = useCallback(
    async (
      page = pageRef.current,
      pageSize = pageSizeRef.current,
      search = debouncedSearchRef.current,
      options?: { silent?: boolean },
    ) => {
      if (!catalogId) {
        return;
      }
      const silent = options?.silent ?? false;

      // Cancel previous pending requests
      if (abortControllerRef.current) {
        abortControllerRef.current.abort();
      }
      const controller = new AbortController();
      abortControllerRef.current = controller;

      if (!silent) {
        dispatch({ type: "SHARED_SET_LOADING", payload: true });
      }
      dispatch({ type: "SHARED_SET_FETCH_ERROR", payload: null });

      try {
        const response = await fetchApplications(
          {
            page,
            page_size: pageSize,
            catalog_id: catalogId,
          },
          search,
          { signal: controller.signal },
        );

        const rows = response.data.map(transformApplicationToRow);

        // If the current page is beyond total_pages (e.g. last item on page N
        // was deleted), correct the page ref + state and immediately re-fetch
        // the last valid page so the table doesn't show stale rows.
        const totalPages = response.pagination?.total_pages ?? 1;
        if (page > totalPages && totalPages >= 1) {
          pageRef.current = totalPages;
          dispatch({ type: "SHARED_SET_PAGE", payload: totalPages });
          void loadApplications(totalPages, pageSize, search, { silent });
          return;
        }

        hasEverLoadedRef.current = true;
        dispatch({
          type: ACTION_TYPES.FETCH_APPLICATIONS_SUCCESS,
          payload: {
            rows,
            pagination: response.pagination,
          },
        } as AppAction);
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
          error instanceof Error
            ? error.message
            : "Failed to load applications";
        dispatch({ type: "SHARED_SET_LOADING", payload: false });
        dispatch({ type: "SHARED_SET_FETCH_ERROR", payload: errorMessage });
      }
    },
    [catalogId],
  );

  // Used by useAutoRefresh; silent while rows are transitional
  const refreshApplications = useCallback(
    () =>
      loadApplications(
        pageRef.current,
        pageSizeRef.current,
        debouncedSearchRef.current,
        { silent: hasTransitionalRowRef.current },
      ),
    [loadApplications],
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
    void loadApplications(1, pageSizeRef.current, debouncedSearch);
  }, [debouncedSearch, loadApplications]);

  // Cleanup on unmount
  useEffect(() => {
    return () => {
      if (abortControllerRef.current) {
        abortControllerRef.current.abort();
      }
    };
  }, []);

  // Mount fetch + 2-minute auto-refresh interval (shared hook).
  // hasData is always true so auto-refresh keeps running on empty/no-match results.
  useAutoRefresh({
    fetchFn: refreshApplications,
    hasData: true,
    isPaused: state.isDeleteDialogOpen || state.isDeleting,
    hasTransitionalRow,
  });

  // Auto-dismiss success export toast after 5 seconds
  useExportToastAutoDismiss({
    exportToastOpen: state.exportToastOpen,
    exportToastKind: state.exportToastKind,
    onDismiss: () => dispatch({ type: "SHARED_HIDE_EXPORT_TOAST" }),
  });

  const handleDeploySubmit = () => {
    loadApplications();
  };

  const handleDelete = async () => {
    if (!state.selectedRowId) {
      dispatch({
        type: "SHARED_SHOW_ERROR",
        payload: { message: "No digital assistant selected for deletion" },
      });
      return;
    }

    dispatch({ type: "SHARED_SET_DELETING", payload: true });

    try {
      await deleteApplication(state.selectedRowId);
      dispatch({ type: "SHARED_CLOSE_DELETE_DIALOG" });

      await loadApplications();
    } catch (err) {
      const msg =
        err instanceof Error
          ? err.message
          : "Failed deleting digital assistant";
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

  // CSV export — shared hook handles multi-page fetch, filter, download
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
      const allData = await fetchAllApplications(
        catalogId,
        state.search.trim(),
      );
      return allData.map(transformApplicationToRow) as unknown as Record<
        string,
        unknown
      >[];
    },
    dispatch,
  });

  const noApplications =
    state.rowsData.length === 0 &&
    !state.isLoading &&
    !state.fetchError &&
    !debouncedSearch;
  const noSearchResults =
    state.rowsData.length === 0 &&
    !state.isLoading &&
    !state.fetchError &&
    !!debouncedSearch;

  // Visible headers for the DataTable (shared utility)
  const visibleHeaders = getVisibleHeaders(HEADERS, state.visibleColumns);

  const selectedRow = state.rowsData.find((r) => r.id === state.selectedRowId);
  // Keep the last selected name so the modal label doesn't blank out while it closes
  const selectedNameSnapshot = useRef("");
  if (selectedRow) selectedNameSnapshot.current = selectedRow.name;
  const selectedItemName = selectedRow?.name ?? selectedNameSnapshot.current;
  // Show the full skeleton only on the very first load
  const showSkeleton = state.isLoading && !hasEverLoadedRef.current;

  // Navigate to DeploymentDetails with integration section pre-selected
  const handleViewIntegration = (rowId: string) => {
    const row = state.rowsData.find((r) => r.id === rowId);
    if (!row) return;
    dispatch({
      type: ACTION_TYPES.SHOW_DEPLOYMENT_DETAILS,
      payload: {
        id: row.id,
        name: row.name,
        status: row.status,
        type: row.type || "Digital assistant",
      },
      defaultSection: "integration",
    } as AppAction);
  };

  // url cache: rowId → resolved URL, error message string, or undefined (not yet fetched)
  const endpointCacheRef = useRef<
    Record<string, { url: string } | { error: string } | undefined>
  >({});

  const handleMenuOpen = useCallback(async (rowId: string) => {
    const cached = endpointCacheRef.current[rowId];
    if (cached && "url" in cached) return;
    try {
      const response = await api.get<ApplicationDetailsApiResponse>(
        APPLICATION_ENDPOINTS.GET_APPLICATION_DETAILS(rowId),
      );
      const uiEndpoint = response.data.services
        ?.find((s) => s.catalog_id === "chat")
        ?.endpoints?.find((e) => e.type === "ui")?.url;
      endpointCacheRef.current[rowId] = uiEndpoint
        ? { url: uiEndpoint }
        : { error: "No chatbot UI endpoint is available for this deployment." };
    } catch {
      endpointCacheRef.current[rowId] = {
        error: "Could not retrieve the chatbot endpoint. Please try again.",
      };
    }
  }, []);

  const handleLaunchEndpointForRow = useCallback((rowId: string) => {
    const cached = endpointCacheRef.current[rowId];
    if (cached && "url" in cached) {
      window.open(cached.url, "_blank", "noopener,noreferrer");
    } else if (cached && "error" in cached) {
      dispatch({
        type: ACTION_TYPES.SHOW_LAUNCH_ERROR_TOAST,
        payload: cached.error,
      } as AppAction);
    } else {
      // Prefetch not yet complete — should not be reachable since the item is
      // disabled while isPrefetching, but guard defensively.
      dispatch({
        type: ACTION_TYPES.SHOW_LAUNCH_ERROR_TOAST,
        payload: "Could not retrieve the chatbot endpoint. Please try again.",
      } as AppAction);
    }
  }, []);

  // Show DeploymentDetails if a deployment is selected
  if (state.showDeploymentDetails && state.selectedDeployment) {
    return (
      <DeploymentDetails
        deployment={state.selectedDeployment}
        onBack={() => {
          dispatch({ type: ACTION_TYPES.HIDE_DEPLOYMENT_DETAILS } as AppAction);
          loadApplications();
        }}
        deploymentSource="Digital assistants"
        defaultSection={state.deploymentDefaultSection}
        onNameUpdate={(newName) =>
          dispatch({
            type: ACTION_TYPES.UPDATE_DEPLOYMENT_NAME,
            payload: newName,
          } as AppAction)
        }
      />
    );
  }

  return (
    <>
      <TableToasts
        // Delete error toast
        toastOpen={state.toastOpen}
        deleteErrorRowName={state.deleteErrorRowName}
        deleteErrorMessage={state.deleteErrorMessage}
        entityLabel="digital assistant"
        onDeleteErrorClose={() => dispatch({ type: "SHARED_HIDE_ERROR" })}
        onDeleteErrorRetry={() => dispatch({ type: "SHARED_RETRY_DELETE" })}
        // Export toast
        exportToastOpen={state.exportToastOpen}
        exportToastKind={state.exportToastKind}
        exportToastMessage={state.exportToastMessage}
        onExportToastClose={() =>
          dispatch({ type: "SHARED_HIDE_EXPORT_TOAST" })
        }
      />
      {state.launchErrorToastOpen && (
        <ToastNotification
          aria-label="close notification"
          kind="error"
          title="Launch service endpoint failed"
          subtitle={state.launchErrorToastMessage}
          onCloseButtonClick={() =>
            dispatch({
              type: ACTION_TYPES.HIDE_LAUNCH_ERROR_TOAST,
            } as AppAction)
          }
          className={sharedStyles.customToast}
          hideCloseButton={false}
        />
      )}

      <Tabs>
        <PageHeader
          title={{ text: pageTitle }}
          subtitle={pageSubtitle}
          fullWidthGrid="xl"
          navigation={
            <TabList aria-label="Digital assistants tabs">
              <Tab>Digital assistant deployments</Tab>
              <Tab>About</Tab>
            </TabList>
          }
        />

        <TabPanels>
          <TabPanel>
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
                        getExpandHeaderProps,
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
                              onRefresh={() => loadApplications()}
                              onExport={() =>
                                dispatch({
                                  type: "SHARED_OPEN_EXPORT_DIALOG",
                                })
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
                                renderIcon={Deploy}
                                onClick={() =>
                                  dispatch({
                                    type: ACTION_TYPES.OPEN_DEPLOY_FLOW,
                                  } as AppAction)
                                }
                              >
                                Deploy
                              </Button>
                            </TableToolbarActions>

                            <Table
                              className={
                                state.isLoading
                                  ? styles.loadingTable
                                  : undefined
                              }
                              {...getTableProps()}
                            >
                              <TableHead>
                                <TableRow>
                                  <TableExpandHeader
                                    {...getExpandHeaderProps()}
                                  />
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
                              {!state.fetchError &&
                                !noApplications &&
                                !noSearchResults && (
                                  <TableBody>
                                    {rows.map((row) => {
                                      const { key: rowKey, ...rowProps } =
                                        getRowProps({
                                          row,
                                        });
                                      const originalRow = state.rowsData.find(
                                        (r: DigitalAssistantRow) =>
                                          r.id === row.id,
                                      );
                                      const hasChildren =
                                        originalRow?.children &&
                                        originalRow.children.length > 0;

                                      return (
                                        <Fragment key={rowKey}>
                                          <TableExpandRow
                                            {...rowProps}
                                            isExpanded={row.isExpanded}
                                          >
                                            {row.cells.map((cell) => {
                                              const {
                                                key: cellKey,
                                                ...cellProps
                                              } = getCellProps({ cell });

                                              return renderCell({
                                                header: cell.info.header,
                                                value: cell.value,
                                                rowId: row.id as string,
                                                dispatch,
                                                cellKey,
                                                cellProps,
                                                rowData: originalRow,
                                                onMenuOpen: handleMenuOpen,
                                                onViewIntegration:
                                                  handleViewIntegration,
                                                onLaunchEndpoint:
                                                  handleLaunchEndpointForRow,
                                              });
                                            })}
                                          </TableExpandRow>
                                          {hasChildren &&
                                            row.isExpanded &&
                                            originalRow.children?.map(
                                              (child: DigitalAssistantRow) => (
                                                <TableRow key={child.id}>
                                                  <TableCell />
                                                  <TableCell>
                                                    {child.name}
                                                  </TableCell>
                                                  {state.visibleColumns
                                                    .status && (
                                                    <TableCell>
                                                      <StatusCell
                                                        value={child.status}
                                                        rowId={child.id}
                                                      />
                                                    </TableCell>
                                                  )}
                                                  {state.visibleColumns
                                                    .uptime && <TableCell />}
                                                  {state.visibleColumns
                                                    .workerResource && (
                                                    <TableCell />
                                                  )}
                                                  {state.visibleColumns
                                                    .workerType && (
                                                    <TableCell />
                                                  )}
                                                  {state.visibleColumns
                                                    .messages && <TableCell />}
                                                  <TableCell />
                                                </TableRow>
                                              ),
                                            )}
                                        </Fragment>
                                      );
                                    })}
                                  </TableBody>
                                )}
                            </Table>

                            <TableEmptyStates
                              fetchError={state.fetchError}
                              noData={noApplications}
                              noSearchResults={noSearchResults}
                              entityName="digital assistant"
                              className={styles.noDataContent}
                            />
                          </TableContainer>

                          {state.totalItems > state.pageSize &&
                            state.rowsData.length > 0 && (
                              <Pagination
                                className={
                                  state.isLoading
                                    ? styles.loadingTable
                                    : undefined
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
                                  void loadApplications(page, pageSize);
                                }}
                              />
                            )}
                        </>
                      )}
                    </DataTable>
                  )}

                  <DeleteConfirmNameModal
                    isOpen={state.isDeleteDialogOpen}
                    isDeleting={state.isDeleting}
                    itemName={selectedItemName}
                    confirmValue={state.confirmValue}
                    modalLabel={`Delete ${selectedItemName}`}
                    primaryButtonLabel="Delete"
                    primaryButtonLoadingLabel="Deleting..."
                    warningText="Deleting a digital assistant deployment permanently removes all associated components, including connected services, runtime metadata, and configurations, and cannot be undone."
                    showInfoNotification
                    infoNotificationTitle="Models will not be deleted."
                    infoNotificationSubtitle="Models created by this deployment are not deleted automatically. If you cancel or delete this deployment, please remove any unused models from the Models page to free up accelerator resources."
                    onConfirmValueChange={(value) =>
                      dispatch({
                        type: "SHARED_SET_CONFIRM_VALUE",
                        payload: value,
                      })
                    }
                    onConfirm={handleDelete}
                    onClose={() =>
                      dispatch({ type: "SHARED_CLOSE_DELETE_DIALOG" })
                    }
                  />

                  <ExportModal
                    isOpen={state.isExportDialogOpen}
                    isExporting={state.isExporting}
                    csvFileName={state.csvFileName}
                    exportErrorMessage={state.exportErrorMessage}
                    onConfirm={downloadCSV}
                    onClose={() =>
                      dispatch({ type: "SHARED_CLOSE_EXPORT_DIALOG" })
                    }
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
          </TabPanel>
          <TabPanel>
            <AboutTab
              onDeployClick={() =>
                dispatch({ type: ACTION_TYPES.OPEN_DEPLOY_FLOW } as AppAction)
              }
            />
          </TabPanel>
        </TabPanels>
      </Tabs>
      <DeployFlow
        open={state.isDeployFlowOpen}
        onClose={() =>
          dispatch({ type: ACTION_TYPES.CLOSE_DEPLOY_FLOW } as AppAction)
        }
        onSubmit={handleDeploySubmit}
      />
    </>
  );
};

export default DigitalAssistantsPage;
