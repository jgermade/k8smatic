// The details panel's reads: /api/inspect/{events,logs,release}.
import { api } from "./api";

export interface KubeEvent {
  id: string;
  object: string;
  type: string;
  reason: string;
  message: string;
  count: number;
  last: string;
}

export interface Logs {
  containers: string[];
  container: string;
  text: string;
  truncated: boolean;
  unavailable?: string;
}

export interface ReleaseInfo {
  name: string;
  namespace: string;
  chart: string;
  version: string;
  appVersion?: string;
  revision: number;
  status: string;
  updated: string;
  values: string;
  masked?: string[];
}

/** At most this many objects per events request (internal/inspect.MaxRefs). */
export const MAX_REFS = 50;

export const fetchEvents = (ids: string[]) => {
  const q = new URLSearchParams();
  for (const id of ids.slice(0, MAX_REFS)) q.append("id", id);
  return api<KubeEvent[]>("GET", `inspect/events?${q}`);
};

export const fetchLogs = (namespace: string, pod: string, container = "", tail = 500) =>
  api<Logs>(
    "GET",
    `inspect/logs?${new URLSearchParams({ namespace, pod, container, tail: String(tail) })}`,
  );

export const fetchRelease = (namespace: string, name: string) =>
  api<ReleaseInfo>("GET", `inspect/release?${new URLSearchParams({ namespace, name })}`);

/** Splits a graph release ("namespace/name") or returns null. */
export const splitRelease = (r?: string): { namespace: string; name: string } | null => {
  const i = r ? r.indexOf("/") : -1;
  return r && i > 0 ? { namespace: r.slice(0, i), name: r.slice(i + 1) } : null;
};

/** Pod references among graph node IDs. */
export const podsOf = (ids: string[]): { namespace: string; name: string }[] =>
  ids
    .filter((id) => id.startsWith("core/Pod/"))
    .map((id) => {
      const [, , namespace, name] = id.split("/");
      return { namespace, name };
    });

/** Shortens the RFC 3339 timestamps the API puts before each log line. */
export const shortTimes = (text: string): string =>
  text.replace(/^\d{4}-\d\d-\d\dT(\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:\d\d) /gm, "$1 ");

/** "3m ago" style age of a timestamp, from now. */
export const age = (iso: string, now = Date.now()): string => {
  const s = Math.max(0, Math.round((now - Date.parse(iso)) / 1000));
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
};
