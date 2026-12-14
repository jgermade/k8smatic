// The Stack page: the stack the UI compares and applies (/api/stack).
import { api, ApiError } from "./api";

/** internal/stackstore.Doc */
export interface StackDoc {
  source: "none" | "file" | "cluster";
  editable: boolean;
  location?: string;
  exists: boolean;
  text: string;
  version?: string;
}

export const fetchStack = () => api<StackDoc>("GET", "stack");
export const saveStack = (text: string, version?: string) =>
  api<StackDoc>("PUT", "stack", { text, version: version ?? "" });

/** The validation problems of a refused save (422), if that is what failed. */
export const problemsOf = (err: unknown): string[] => {
  if (!(err instanceof ApiError) || err.status !== 422) return [];
  const d = err.data as { problems?: unknown } | undefined;
  return Array.isArray(d?.problems)
    ? d.problems.filter((p): p is string => typeof p === "string")
    : [];
};
