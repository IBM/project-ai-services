import React from "react";
import { Link, OverflowMenu, OverflowMenuItem } from "@carbon/react";
import { ErrorFilled, InProgress, Delete } from "@carbon/icons-react";
import StatusTag, {
  type StatusTone,
  type StatusTagConfig,
  getStatusTone,
} from "@/components/StatusTag";
import sharedStyles from "@/components/Table/table.shared.module.scss";

export interface SharedCellRendererProps {
  value: unknown;
  rowId: string;
  rowData?: {
    status?: string;
    tone?: StatusTone;
    status_tone?: StatusTone;
    statusMap?: Record<string, StatusTone | StatusTagConfig>;
    [key: string]: unknown;
  };
}

export interface StatusCellProps extends SharedCellRendererProps {
  statusMap?: Record<string, StatusTone | StatusTagConfig>;
  tone?: StatusTone;
}

export interface ActionCellProps {
  rowId: string;
  rowData?: { status?: string };
  onDelete: (rowId: string) => void;
  // Each table has its own delete eligibility rule and passes it explicitly.
  isDeleteEnabled: (status: string | undefined) => boolean;
  /** Called when the overflow menu opens — use to prefetch data keyed by rowId */
  onMenuOpen?: (rowId: string) => Promise<void>;
  /** Called when the user clicks "View integration endpoints" — only enabled when Running */
  onViewIntegration?: (rowId: string) => void;
  /** Called when the user clicks "Launch service endpoint" — only enabled when Running */
  onLaunchEndpoint?: (rowId: string) => void;
}

export interface NameCellProps {
  value: unknown;
  rowId: string;
  rowData?: { status?: string; type?: string };
  onNameClick?: (
    id: string,
    name: string,
    status: string,
    type: string,
  ) => void;
  /** When true, the name renders as a clickable link; otherwise plain text. */
  isLinkEnabled?: boolean;
}

export const StatusCell = ({
  value,
  rowData,
  statusMap,
  tone,
}: StatusCellProps) => (
  <StatusTag
    status={String(value)}
    tone={
      tone ??
      ((rowData?.tone ?? rowData?.status_tone) as StatusTone | undefined)
    }
    statusMap={
      statusMap ??
      (rowData?.statusMap as
        Record<string, StatusTone | StatusTagConfig> | undefined)
    }
  />
);

export interface MessageCellProps extends SharedCellRendererProps {
  /**
   * Statuses that indicate a clean/healthy state — message is suppressed when
   * the row's status is in this list, when its tone is "success", or when the message is empty.
   * Defaults to generic healthy statuses: ["Running", "connected"].
   */
  hideStatuses?: string[];
  /**
   * Statuses that warrant the error icon instead of the in-progress icon.
   * Defaults to generic error statuses: ["Error", "offline"].
   */
  errorStatuses?: string[];
}

// Case-insensitive status lookup, matching StatusTag (services may forward any case)
const matchesStatus = (statuses: string[], status: string): boolean => {
  const lower = status.toLowerCase();
  return statuses.some((candidate) => candidate.toLowerCase() === lower);
};

// Renders the messages column with an appropriate icon (or hides it when healthy)
export const MessageCell = ({
  value,
  rowData,
  hideStatuses = ["Running", "connected"],
  errorStatuses = ["Error", "offline"],
}: MessageCellProps) => {
  const message = String(value || "");
  const status = rowData?.status || "";
  const tone =
    ((rowData?.tone ?? rowData?.status_tone) as StatusTone | undefined) ??
    getStatusTone(status, undefined, rowData?.statusMap);

  // Hide message when the row is in a clean/healthy state (success tone or matched status) or message is empty
  if (tone === "success" || matchesStatus(hideStatuses, status) || !message) {
    return <span></span>;
  }

  let MessageIcon;
  let iconClassName: string;

  // Hard-failure statuses (or error tone) get the error icon; everything else gets the in-progress icon
  if (tone === "error" || matchesStatus(errorStatuses, status)) {
    MessageIcon = ErrorFilled;
    iconClassName = sharedStyles.messageIconError;
  } else {
    MessageIcon = InProgress;
    iconClassName = sharedStyles.messageIconInfo;
  }

  return (
    <div className={sharedStyles.messageWithIcon}>
      <MessageIcon size={16} className={iconClassName} />
      <span className={sharedStyles.messageText}>{message}</span>
    </div>
  );
};

export const ActionCell = ({
  rowId,
  rowData,
  onDelete,
  isDeleteEnabled,
  onMenuOpen,
  onViewIntegration,
  onLaunchEndpoint,
}: ActionCellProps) => {
  const [isPrefetching, setIsPrefetching] = React.useState(false);
  const deleteEnabled = isDeleteEnabled(rowData?.status);
  const isRunning = rowData?.status === "Running";

  const handleOpen = React.useCallback(async () => {
    if (!onMenuOpen) return;
    setIsPrefetching(true);
    await onMenuOpen(rowId);
    setIsPrefetching(false);
  }, [onMenuOpen, rowId]);

  return (
    <OverflowMenu
      size="lg"
      flipped
      aria-label="Actions"
      onOpen={onMenuOpen ? handleOpen : undefined}
    >
      {onViewIntegration ? (
        <OverflowMenuItem
          itemText="View integration endpoints"
          disabled={!isRunning}
          onClick={() => onViewIntegration(rowId)}
        />
      ) : null}
      {onLaunchEndpoint ? (
        <OverflowMenuItem
          itemText="Launch service endpoint"
          disabled={!isRunning || isPrefetching}
          onClick={() => onLaunchEndpoint(rowId)}
        />
      ) : null}
      <OverflowMenuItem
        itemText={
          <div className={sharedStyles.deleteMenuItem}>
            <span>Delete</span>
            <Delete size={16} />
          </div>
        }
        isDelete
        disabled={!deleteEnabled}
        onClick={() => onDelete(rowId)}
      />
    </OverflowMenu>
  );
};

export const NameCell = ({
  value,
  rowId,
  rowData,
  onNameClick,
  isLinkEnabled,
}: NameCellProps) => {
  if (!isLinkEnabled || !onNameClick) {
    return <span>{String(value)}</span>;
  }

  return (
    <Link
      href="#"
      onClick={(e: React.MouseEvent<HTMLAnchorElement>) => {
        e.preventDefault();
        e.stopPropagation();
        onNameClick(
          rowId,
          String(value),
          rowData?.status || "Unknown",
          rowData?.type || "",
        );
      }}
    >
      {String(value)}
    </Link>
  );
};
