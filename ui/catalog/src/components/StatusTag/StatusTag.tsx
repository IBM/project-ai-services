import { Tag } from "@carbon/react";
import {
  CheckmarkFilled,
  PauseOutline,
  ErrorFilled,
  InProgress,
} from "@carbon/icons-react";
import styles from "./StatusTag.module.scss";

export type StatusTone =
  "success" | "error" | "info" | "in_progress" | "inProgress" | "secondary";

export type TagType =
  | "red"
  | "magenta"
  | "purple"
  | "blue"
  | "cyan"
  | "teal"
  | "green"
  | "gray"
  | "cool-gray"
  | "warm-gray"
  | "high-contrast"
  | "outline";

export interface StatusTagConfig {
  tagType: TagType;
  icon: React.ComponentType<{ size?: number; className?: string }>;
  className: string;
}

// Tone-to-visual mapping for tag colors, icons, and CSS classes
export const TONE_CONFIG: Record<StatusTone, StatusTagConfig> = {
  success: {
    tagType: "green",
    icon: CheckmarkFilled,
    className: styles.statusTagSuccess,
  },
  error: {
    tagType: "red",
    icon: ErrorFilled,
    className: styles.statusTagError,
  },
  info: {
    tagType: "blue",
    icon: InProgress,
    className: styles.statusTagInfo,
  },
  in_progress: {
    tagType: "blue",
    icon: InProgress,
    className: styles.statusTagInfo,
  },
  inProgress: {
    tagType: "blue",
    icon: InProgress,
    className: styles.statusTagInfo,
  },
  secondary: {
    tagType: "gray",
    icon: PauseOutline,
    className: styles.statusTagSecondary,
  },
};

// Fallback configuration for unknown statuses
export const DEFAULT_STATUS_CONFIG: StatusTagConfig = {
  tagType: "gray",
  icon: PauseOutline,
  className: styles.statusTagSecondary,
};

// Default mapping from common status names to visual tones or specific configs
export const DEFAULT_STATUS_MAP: Record<string, StatusTone | StatusTagConfig> =
  {
    // Deployment statuses
    initializing: "info",
    downloading: "info",
    deploying: "info",
    deleting: "info",
    running: "success",
    error: "error",
    // Data source connector statuses
    connected: "success",
    offline: "error",
    // Worker statuses
    ready: "success",
    pending: "info",
    disconnected: "error",
    // Application datasource statuses
    "up to date": "success",
    "out of sync": "error",
    syncing: "info",
    "delete pending": "info",
    // Service pod was unreachable when the catalog last attempted to fetch sync state
    unknown: {
      tagType: "gray",
      icon: ErrorFilled,
      className: styles.statusTagSecondary,
    },
    // Generic lifecycle statuses forwarded by services
    // TODO(backend): move service statuses to datasource.ui.status_tones
    accepted: "info",
    training: "info",
    trained: "success",
    failed: "error",
  };

export interface StatusTagProps {
  status: string;
  tone?: StatusTone;
  statusMap?: Record<string, StatusTone | StatusTagConfig>;
  className?: string;
}

// Resolves the tone ("success", "error", "info", "in_progress", "secondary") for a status
export const getStatusTone = (
  status: string,
  tone?: StatusTone,
  statusMap?: Record<string, StatusTone | StatusTagConfig>,
): StatusTone | undefined => {
  if (tone && TONE_CONFIG[tone]) {
    return tone;
  }

  const normalized = status.toLowerCase();

  if (statusMap) {
    const override = statusMap[status] ?? statusMap[normalized];
    if (typeof override === "string" && TONE_CONFIG[override as StatusTone]) {
      return override as StatusTone;
    }
  }

  if (TONE_CONFIG[normalized as StatusTone]) {
    return normalized as StatusTone;
  }

  const defaultEntry =
    DEFAULT_STATUS_MAP[status] ?? DEFAULT_STATUS_MAP[normalized];
  if (
    typeof defaultEntry === "string" &&
    TONE_CONFIG[defaultEntry as StatusTone]
  ) {
    return defaultEntry as StatusTone;
  }

  return undefined;
};

// Resolves tagType, icon, and className based on tone, override statusMap, and default mappings
const resolveStatusConfig = (
  status: string,
  tone?: StatusTone,
  statusMap?: Record<string, StatusTone | StatusTagConfig>,
): StatusTagConfig => {
  if (tone && TONE_CONFIG[tone]) {
    return TONE_CONFIG[tone];
  }

  const normalized = status.toLowerCase();

  if (statusMap) {
    const override = statusMap[status] ?? statusMap[normalized];
    if (override) {
      if (typeof override === "string" && TONE_CONFIG[override as StatusTone]) {
        return TONE_CONFIG[override as StatusTone];
      }
      if (typeof override === "object") {
        return override;
      }
    }
  }

  if (TONE_CONFIG[normalized as StatusTone]) {
    return TONE_CONFIG[normalized as StatusTone];
  }

  const defaultEntry =
    DEFAULT_STATUS_MAP[status] ?? DEFAULT_STATUS_MAP[normalized];
  if (defaultEntry) {
    if (
      typeof defaultEntry === "string" &&
      TONE_CONFIG[defaultEntry as StatusTone]
    ) {
      return TONE_CONFIG[defaultEntry as StatusTone];
    }
    if (typeof defaultEntry === "object") {
      return defaultEntry;
    }
  }

  return DEFAULT_STATUS_CONFIG;
};

// Formats an all-uppercase status string to title case (e.g. "TRAINED" -> "Trained")
const toDisplayStatus = (status: string): string =>
  status.length > 1 && status === status.toUpperCase()
    ? status.charAt(0) + status.slice(1).toLowerCase()
    : status;

// Renders a status as a colour-coded Carbon tag with an icon
const StatusTag = ({ status, tone, statusMap, className }: StatusTagProps) => {
  const config = resolveStatusConfig(status, tone, statusMap);

  return (
    <Tag
      type={config.tagType}
      size="md"
      renderIcon={config.icon}
      className={
        className ? `${config.className} ${className}` : config.className
      }
    >
      {toDisplayStatus(status)}
    </Tag>
  );
};

export default StatusTag;
