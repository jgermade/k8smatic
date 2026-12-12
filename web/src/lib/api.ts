/** Base path of the k8smatic HTTP API, served by the Go binary. */
export const API_BASE = "/api/";

/** Builds an API URL from a path, normalizing leading slashes. */
export function apiUrl(path: string): string {
  return API_BASE + path.replace(/^\/+/, "");
}
