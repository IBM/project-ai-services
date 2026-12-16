import { NoDataEmptyState } from "@carbon/ibm-products";
import { Layer } from "@carbon/react";

interface TableEmptyStatesProps {
  /** Non-null means a fetch error occurred — show the error message. */
  fetchError: string | null;
  /** True when the table has no rows and no fetch error. */
  noData: boolean;
  /** True when the current search/filter produces zero visible rows. */
  noSearchResults: boolean;
  /**
   * Singular lower-case entity name, e.g. "digital assistant" or "service".
   * Used to generate human-readable titles and subtitles.
   */
  entityName: string;
  /** Override the default "no data" title. */
  noDataTitle?: string;
  /** Override the default "no data" subtitle. */
  noDataSubtitle?: string;
  /** Optional CSS class forwarded to the Layer container wrapping the empty state. */
  className?: string;
}

const TableEmptyStates = ({
  fetchError,
  noData,
  noSearchResults,
  entityName,
  noDataTitle,
  noDataSubtitle,
  className,
}: TableEmptyStatesProps) => {
  if (fetchError) {
    return (
      <Layer withBackground className={className}>
        <NoDataEmptyState
          title={`Error loading ${entityName}s`}
          subtitle={fetchError}
        />
      </Layer>
    );
  }

  if (noData) {
    return (
      <Layer withBackground className={className}>
        <NoDataEmptyState
          title={noDataTitle ?? `Start by adding a ${entityName}`}
          subtitle={
            noDataSubtitle ?? `To deploy a new ${entityName}, click Deploy.`
          }
        />
      </Layer>
    );
  }

  if (noSearchResults) {
    return (
      <Layer withBackground className={className}>
        <NoDataEmptyState
          title="No data"
          subtitle="Try adjusting your search or filter."
        />
      </Layer>
    );
  }

  return null;
};

export default TableEmptyStates;
