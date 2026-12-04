import { Tag } from "@carbon/react";
import {
  CheckmarkFilled,
  PauseOutline,
  ErrorFilled,
  InProgress,
} from "@carbon/icons-react";
import styles from "./StatusTag.module.scss";

export type StatusTone =
  "success" | "error" | "info" | "in_progress" | "secondary";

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

// The single lookup order for a status: tone prop, caller's statusMap, status named like a tone, DEFAULT_STATUS_MAP.
// Returns a tone name or a custom config; undefined when nothing maps.
const resolveEntry = (
  status: string,
  tone?: StatusTone,
  statusMap?: Record<string, StatusTone | StatusTagConfig>,
): StatusTone | StatusTagConfig | undefined => {
  if (tone && TONE_CONFIG[tone]) {
    return tone;
  }

  const normalized = status.toLowerCase();
  const candidates: Array<StatusTone | StatusTagConfig | undefined> = [
    statusMap?.[status] ?? statusMap?.[normalized],
    TONE_CONFIG[normalized as StatusTone]
      ? (normalized as StatusTone)
      : undefined,
    DEFAULT_STATUS_MAP[status] ?? DEFAULT_STATUS_MAP[normalized],
  ];

  return candidates.find(
    (entry) =>
      typeof entry === "object" ||
      (typeof entry === "string" && TONE_CONFIG[entry]),
  );
};

// Resolves the tone ("success", "error", "info", "in_progress", "secondary") for a status
export const getStatusTone = (
  status: string,
  tone?: StatusTone,
  statusMap?: Record<string, StatusTone | StatusTagConfig>,
): StatusTone | undefined => {
  const entry = resolveEntry(status, tone, statusMap);
  return typeof entry === "string" ? entry : undefined;
};

// Resolves tagType, icon, and className for a status from the same lookup as getStatusTone
const resolveStatusConfig = (
  status: string,
  tone?: StatusTone,
  statusMap?: Record<string, StatusTone | StatusTagConfig>,
): StatusTagConfig => {
  const entry = resolveEntry(status, tone, statusMap);
  if (!entry) {
    return DEFAULT_STATUS_CONFIG;
  }
  return typeof entry === "string" ? TONE_CONFIG[entry] : entry;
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
