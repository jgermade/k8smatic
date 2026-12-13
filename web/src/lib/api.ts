/** Base path of the k8smatic HTTP API, served by the Go binary. */
export const API_BASE = "/api/";

/** Builds an API URL from a path, normalizing leading slashes. */
export function apiUrl(path: string): string {
  return API_BASE + path.replace(/^\/+/, "");
}

export type Role = "owner" | "admin";

export interface Passkey {
  id: string;
  name: string;
  createdAt: string;
  lastUsed?: string;
}

export interface User {
  id: string;
  email: string;
  role: Role;
  createdAt: string;
  passkeys: Passkey[];
}

export interface AppState {
  setupRequired: boolean;
  user: User | null;
  /** A mail server to prefill in setup (local development: Mailpit). */
  setupSmtp?: { host: string; port: number; security: string };
}

export interface SMTPSettings {
  host: string;
  port: number;
  username?: string;
  password?: string;
  from: string;
  security: "starttls" | "tls" | "none";
}

/** An error answer from the API: the message is meant for people. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    /** The whole error answer, for endpoints that add details. */
    readonly data?: unknown,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

/**
 * Calls the API. Bodies are JSON; the server refuses anything else on
 * state-changing requests, which is part of its cross-site protection.
 */
export async function api<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  const init: RequestInit = { method, credentials: "same-origin", headers: {} };
  if (body !== undefined) {
    init.body = JSON.stringify(body);
    (init.headers as Record<string, string>)["Content-Type"] = "application/json";
  }
  const resp = await fetch(apiUrl(path), init);
  const text = await resp.text();
  const data: unknown = text ? JSON.parse(text) : undefined;
  if (!resp.ok) {
    const msg =
      data && typeof data === "object" && "error" in data && typeof data.error === "string"
        ? data.error
        : `request failed (${resp.status})`;
    throw new ApiError(resp.status, msg, data);
  }
  return data as T;
}

/** A readable message for anything a handler caught. */
export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) return err.message;
  if (err instanceof DOMException && err.name === "NotAllowedError") {
    return "The passkey request was cancelled or timed out.";
  }
  if (err instanceof Error) return err.message;
  return String(err);
}

/** Reads the one-time setup token from a "#setup=<token>" location hash. */
export function setupTokenFromHash(hash: string): string {
  const m = /(?:^#|&)setup=([A-Za-z0-9_-]+)/.exec(hash);
  return m ? m[1] : "";
}

export type Health = "healthy" | "progressing" | "unhealthy" | "missing" | "unknown";

export interface ClusterNode {
  name: string;
  ready: boolean;
  roles: string[] | null;
  version: string;
  problems?: string[];
}

export interface Release {
  id: string;
  revision?: number;
  chart?: string;
  version?: string;
  helmStatus?: string;
  stack?: string;
  health: Health;
  problems?: string[];
}

export interface ClusterReport {
  server: string;
  version: string;
  nodes: ClusterNode[] | null;
  releases: Release[] | null;
}
