// The visual diff: what applying the stack file would do (/api/diff, from
// internal/server.Plan), laid over the live graph. Pure functions; the view
// draws the result with the usual graph pipeline.
import type { ChangeAction, Graph, GraphEdge, GraphNode } from "./graph";
import { api } from "./api";

/** One object applying would change (internal/apply.ObjectChange). */
export interface ObjectChange {
  action: ChangeAction;
  group: string;
  version: string;
  kind: string;
  namespace?: string;
  name: string;
  /** Unified diff of the object as YAML, live -> after apply. Secret values
   * are never in it. */
  diff: string;
}

/** What applying would do to one release (internal/apply.ReleaseDiff). */
export interface ReleaseDiff {
  id: string;
  install: boolean;
  orphan?: boolean;
  /** Why apply would leave the release alone (the cluster already runs that
   * component, e.g. the Traefik bundled with k3s). */
  skipped?: string;
  changes: ObjectChange[] | null;
}

export interface Plan {
  stack: string;
  releases: ReleaseDiff[];
  /** Graph of the rendered objects: where created objects go. */
  graph: Graph;
  at: string;
}

export const fetchPlan = () => api<Plan>("GET", "diff");

/** The graph node ID of a changed object (same as internal/graph.ID). */
export const changeId = (c: Pick<ObjectChange, "group" | "kind" | "namespace" | "name">) =>
  `${c.group || "core"}/${c.kind}/${c.namespace ?? ""}/${c.name}`;

export interface Summary {
  create: number;
  update: number;
  delete: number;
  /** Releases that would be installed. */
  install: string[];
  /** Releases of the stack that are no longer in the file. */
  orphans: string[];
  /** Releases apply would leave alone, with the reason. */
  skipped: { id: string; reason: string }[];
}

export const summarize = (p: Plan): Summary => {
  const s: Summary = { create: 0, update: 0, delete: 0, install: [], orphans: [], skipped: [] };
  for (const r of p.releases) {
    if (r.orphan) s.orphans.push(r.id);
    if (r.skipped) s.skipped.push({ id: r.id, reason: r.skipped });
    if (r.install) s.install.push(r.id);
    for (const c of r.changes ?? []) s[c.action]++;
  }
  return s;
};

export const inSync = (s: Summary) =>
  s.create + s.update + s.delete === 0 && !s.install.length && !s.orphans.length;

/** Every change by graph node ID. */
export const changesById = (p: Plan): Map<string, ObjectChange> => {
  const m = new Map<string, ObjectChange>();
  for (const r of p.releases) for (const c of r.changes ?? []) m.set(changeId(c), c);
  return m;
};

/**
 * overlay marks the live graph with the plan: changed and deleted objects get
 * their action, and objects that would be created are added (from the plan's
 * graph, with "unknown" health) together with the plan's edges that touch
 * them, flagged as planned.
 */
export const overlay = (live: Graph, plan: Plan): Graph => {
  const changes = changesById(plan);
  const liveIds = new Set(live.nodes.map((n) => n.id));
  const nodes: GraphNode[] = live.nodes.map((n) => {
    const c = changes.get(n.id);
    // A "create" for an object that exists already (the live graph moved
    // on since the plan): show it as an update.
    return c ? { ...n, change: c.action === "create" ? "update" : c.action } : n;
  });
  const added = new Set<string>();
  for (const n of plan.graph.nodes) {
    if (liveIds.has(n.id) || changes.get(n.id)?.action !== "create") continue;
    nodes.push({ ...n, health: "unknown", message: undefined, change: "create" });
    added.add(n.id);
  }
  const planned: GraphEdge[] = plan.graph.edges
    .filter((e) => added.has(e.from) || added.has(e.to))
    .filter(
      (e) => (liveIds.has(e.from) || added.has(e.from)) && (liveIds.has(e.to) || added.has(e.to)),
    )
    .map((e) => ({ ...e, planned: true }));
  return { ...live, nodes, edges: [...live.edges, ...planned] };
};

export interface DiffLine {
  kind: "add" | "del" | "hunk" | "file" | "ctx";
  text: string;
}

/** Splits a unified diff into lines the panel can color. */
export const diffLines = (text: string): DiffLine[] =>
  text
    .replace(/\n$/, "")
    .split("\n")
    .map((line): DiffLine => {
      if (line.startsWith("+++") || line.startsWith("---")) return { kind: "file", text: line };
      if (line.startsWith("@@")) return { kind: "hunk", text: line };
      if (line.startsWith("+")) return { kind: "add", text: line };
      if (line.startsWith("-")) return { kind: "del", text: line };
      return { kind: "ctx", text: line };
    });

/** Words for an action, as the graph and the panel show it. */
export const ACTION_LABEL: Record<ChangeAction, string> = {
  create: "add",
  update: "change",
  delete: "remove",
};
