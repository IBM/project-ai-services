import { useState, type FC } from "react";
import {
  Button,
  DataTableSkeleton,
  InlineNotification,
  Pagination,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableHeader,
  TableRow,
  TableSelectRow,
  TableToolbar,
  TableToolbarContent,
  TableToolbarSearch,
} from "@carbon/react";
import { Filter } from "@carbon/icons-react";
import FilterPanel from "@/components/FilterPanel";
import type { ModelDeployment } from "@/types/api.types";
import { formatDateTime } from "@/utils/time";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import { useModelInstances } from "../../hooks/useModelInstances";
import { useModelInstanceFilterOptions } from "../../hooks/useModelInstanceFilterOptions";
import styles from "./DeployedInstancesTable.module.scss";

const PAGE_SIZES = [5, 10, 20];

const toggleValue = (list: string[], value: string) =>
  list.includes(value) ? list.filter((v) => v !== value) : [...list, value];

const HEADERS = ["Instance name", "Created", "Model", "Backend", "Services"];

export interface DeployedInstancesTableProps {
  /** `instances.url` of the selected provider. */
  instancesUrl: string;
  componentType: string;
  selectedInstanceId?: string;
  onSelect: (instance: ModelDeployment) => void;
}

/** Radio-select table of the already-deployed instances of a model component. */
export const DeployedInstancesTable: FC<DeployedInstancesTableProps> = ({
  instancesUrl,
  componentType,
  selectedInstanceId,
  onSelect,
}) => {
  const [search, setSearch] = useState("");
  const debouncedSearch = useDebouncedValue(search.trim(), 400);
  const [isFilterPanelOpen, setIsFilterPanelOpen] = useState(false);
  const [selectedModels, setSelectedModels] = useState<string[]>([]);
  const [selectedProviders, setSelectedProviders] = useState<string[]>([]);
  const { backendOptions, modelOptions } = useModelInstanceFilterOptions(
    instancesUrl,
    componentType,
  );
  const hasActiveFilters =
    selectedModels.length > 0 || selectedProviders.length > 0;

  // The page belongs to the search and filters it was chosen under; changing either
  // starts at page 1 without first requesting the old page number for the new query.
  const queryKey = JSON.stringify([
    debouncedSearch,
    selectedProviders,
    selectedModels,
  ]);
  const [paging, setPaging] = useState({
    page: 1,
    pageSize: PAGE_SIZES[0],
    queryKey,
  });
  const page = paging.queryKey === queryKey ? paging.page : 1;
  const { pageSize } = paging;

  const { instances, totalItems, loading, hasLoaded, error } =
    useModelInstances(
      instancesUrl,
      componentType,
      page,
      pageSize,
      debouncedSearch,
      { providerIds: selectedProviders, models: selectedModels },
    );
  const groupName = `${componentType}-instance`;

  // Full skeleton only on the very first load; later loads dim the table.
  if (!hasLoaded && loading) {
    return (
      <DataTableSkeleton
        headers={HEADERS.map((header) => ({ header }))}
        columnCount={HEADERS.length + 1}
        rowCount={pageSize}
        showToolbar={false}
      />
    );
  }

  if (error) {
    return (
      <InlineNotification
        kind="error"
        title="Failed to load deployed model instances."
        subtitle={error}
        lowContrast
        hideCloseButton
      />
    );
  }

  return (
    <div className={styles.tableContent}>
      {isFilterPanelOpen && (
        <FilterPanel
          title="Filters"
          ariaLabel="Model instance filters"
          onClose={() => setIsFilterPanelOpen(false)}
          groups={[
            {
              id: `${componentType}-instance-model`,
              title: "Model",
              options: modelOptions,
              selected: selectedModels,
              onToggle: (id) =>
                setSelectedModels((list) => toggleValue(list, id)),
            },
            {
              id: `${componentType}-instance-backend`,
              title: "Backend",
              options: backendOptions,
              selected: selectedProviders,
              onToggle: (id) =>
                setSelectedProviders((list) => toggleValue(list, id)),
            },
          ]}
          onReset={() => {
            setSelectedModels([]);
            setSelectedProviders([]);
          }}
        />
      )}
      <TableContainer className={styles.tableContainer}>
        <TableToolbar>
          <TableToolbarContent>
            <TableToolbarSearch
              persistent
              placeholder="Search for details"
              value={search}
              onChange={(_event, value) => setSearch(value ?? "")}
            />
            <Button
              hasIconOnly
              kind="ghost"
              renderIcon={Filter}
              iconDescription="Filter"
              aria-expanded={isFilterPanelOpen}
              isSelected={isFilterPanelOpen}
              size="lg"
              onClick={() => setIsFilterPanelOpen((open) => !open)}
            />
          </TableToolbarContent>
        </TableToolbar>
        <Table
          className={loading ? styles.loadingTable : undefined}
          size="lg"
          aria-label={`Deployed ${componentType} instances`}
        >
          <TableHead>
            <TableRow>
              <TableHeader aria-label="Select instance" />
              {HEADERS.map((header) => (
                <TableHeader key={header}>{header}</TableHeader>
              ))}
            </TableRow>
          </TableHead>
          <TableBody>
            {instances.map((instance) => (
              <TableRow
                key={instance.id}
                isSelected={instance.id === selectedInstanceId}
              >
                <TableSelectRow
                  radio
                  id={`${groupName}-${instance.id}`}
                  name={groupName}
                  ariaLabel={`Select ${instance.name}`}
                  checked={instance.id === selectedInstanceId}
                  onSelect={() => onSelect(instance)}
                />
                <TableCell>{instance.name}</TableCell>
                <TableCell>{formatDateTime(instance.created_at)}</TableCell>
                <TableCell>{instance.model}</TableCell>
                <TableCell>{instance.provider?.name ?? "—"}</TableCell>
                <TableCell>{instance.connected_services}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
        {!loading && instances.length === 0 && (
          <p className={styles.emptyMessage}>
            {debouncedSearch || hasActiveFilters
              ? "No instances match your search or filters."
              : "No deployed model instances are available. Turn on the toggle to register a new one."}
          </p>
        )}
        {totalItems > 0 && (
          <Pagination
            className={loading ? styles.loadingTable : undefined}
            disabled={loading}
            page={page}
            pageSize={pageSize}
            pageSizes={PAGE_SIZES}
            totalItems={totalItems}
            onChange={({
              page: nextPage,
              pageSize: nextSize,
            }: {
              page: number;
              pageSize: number;
            }) =>
              setPaging({
                page: nextPage,
                pageSize: nextSize,
                queryKey,
              })
            }
          />
        )}
      </TableContainer>
    </div>
  );
};
