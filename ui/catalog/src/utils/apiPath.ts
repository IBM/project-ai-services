import { API_BASE_URL } from "@/constants/env.constants";

/**
 * Normalises an API path from a deploy-options link by stripping the API_BASE_URL
 * prefix if present, since axios already sets baseURL and would double-prefix it.
 * A trailing slash on API_BASE_URL is ignored so "/api/v1" and "/api/v1/" behave alike.
 */
export function normalizeApiPath(path: string): string {
  const base = API_BASE_URL.replace(/\/$/, "");
  return path.startsWith(base + "/") || path === base
    ? path.slice(base.length)
    : path;
}
