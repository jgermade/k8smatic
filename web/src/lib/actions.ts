// Node actions (restart, scale, delete a Pod) and stack actions (apply,
// rollback) from the web UI. The server runs them as the signed-in user.
import type { ViewNode } from "./graph";
import { api } from "./api";

export type ActionKind = "restart" | "scale" | "delete";

/** POST /api/actions body (internal/actions.Request). */
export interface ActionRequest {
  action: ActionKind;
  group: string;
  kind: string;
  namespace: string;
  name: string;
  replicas?: number;
}

export interface ActionResult {
  message: string;
  /** Set when the change will not last (scaling a Helm-managed object). */
  warning?: string;
}

export interface Outcome {
  id: string;
  action: string;
  revision?: number;
  /** Why a release was skipped (action "skipped"). */
  reason?: string;
}

export interface ApplyResult {
  outcomes: Outcome[] | null;
  log: string;
}

export interface Revision {
  revision: number;
  status: string;
  chart: string;
  appVersion?: string;
  updated: string;
  description?: string;
  /** Made by this stack: only those can be rolled back to. */
  stack: boolean;
}

export interface RollbackResult {
  id: string;
  from: number;
  to: number;
  revision: number;
}

export const MAX_REPLICAS = 100;

export const runAction = (req: ActionRequest) => api<ActionResult>("POST", "actions", req);
export const applyStack = () => api<ApplyResult>("POST", "apply", {});
export const fetchHistory = (namespace: string, name: string) =>
  api<Revision[]>(
    "GET",
    `releases/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/history`,
  );
export const rollback = (namespace: string, name: string, to: number) =>
  api<RollbackResult>(
    "POST",
    `releases/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/rollback`,
    { to },
  );

/** The object behind a graph node ID ("core" is the core API group). */
export const objectOf = (id: string) => {
  const [group, kind, namespace, name] = id.split("/");
  return { group: group === "core" ? "" : group, kind, namespace, name };
};

const restartable = new Set(["apps/Deployment", "apps/StatefulSet", "apps/DaemonSet"]);
const scalable = new Set(["apps/Deployment", "apps/StatefulSet", "apps/ReplicaSet"]);

/** What can be done to a node; nothing for groups, objects not created yet,
 * or kinds without actions. */
export interface Available {
  /** The workload to restart or scale, when there is one. */
  workload?: { group: string; kind: string; namespace: string; name: string };
  restart: boolean;
  scale: boolean;
  /** Pods that can be deleted (the node's own, or a replicas node's). */
  pods: { namespace: string; name: string }[];
}

export const available = (n: ViewNode): Available => {
  const none: Available = { restart: false, scale: false, pods: [] };
  if (n.group || n.change === "create") return none;
  const pods = n.members
    .filter((id) => id.startsWith("core/Pod/"))
    .map((id) => {
      const o = objectOf(id);
      return { namespace: o.namespace, name: o.name };
    });
  if (n.members.length !== 1 || n.id.startsWith("pods:")) return { ...none, pods };
  const o = objectOf(n.members[0]);
  const key = `${o.group}/${o.kind}`;
  if (!restartable.has(key) && !scalable.has(key)) return { ...none, pods };
  return { workload: o, restart: restartable.has(key), scale: scalable.has(key), pods };
};

/** Parses a replicas field; null when it is not a whole number in range. */
export const parseReplicas = (s: string): number | null => {
  if (!/^\d+$/.test(s.trim())) return null;
  const n = Number(s.trim());
  return n <= MAX_REPLICAS ? n : null;
};

/** The revision a rollback without --to goes to: the last good one before
 * the current (same rule as internal/apply). */
export const previousGood = (revs: Revision[]): Revision | null => {
  const sorted = [...revs].sort((a, b) => a.revision - b.revision);
  for (let i = sorted.length - 2; i >= 0; i--) {
    if (sorted[i].status === "deployed" || sorted[i].status === "superseded") return sorted[i];
  }
  return null;
};

/** Whether a revision can be rolled back to (mirrors the server's checks). */
export const canRollBackTo = (r: Revision, revs: Revision[]): boolean => {
  const current = Math.max(...revs.map((x) => x.revision));
  return (
    r.stack && r.revision !== current && (r.status === "deployed" || r.status === "superseded")
  );
};
