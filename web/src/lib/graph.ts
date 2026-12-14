// The resource graph as the server sends it, and the pure steps that turn it
// into what the view draws: fold noise away, group by namespace and Helm
// release, collapse groups, and lay it out with ELK.
import type { ElkExtendedEdge, ElkNode } from "elkjs/lib/elk-api";

export type Health = "healthy" | "progressing" | "unhealthy" | "unknown";
export type EdgeKind = "owns" | "routes" | "mounts";
/** What applying the stack would do to an object (visual diff, lib/diff). */
export type ChangeAction = "create" | "update" | "delete";

/** A node from /api/graph/events (internal/graph.Node). */
export interface GraphNode {
  id: string;
  kind: string;
  group?: string;
  namespace?: string;
  name: string;
  release?: string;
  health: Health;
  message?: string;
  owner?: string;
  /** Set by the visual diff; "create" nodes do not exist yet. */
  change?: ChangeAction;
}

export interface GraphEdge {
  from: string;
  to: string;
  kind: EdgeKind;
  /** The edge only exists in the plan (an end would be created). */
  planned?: boolean;
}

export interface Graph {
  nodes: GraphNode[];
  edges: GraphEdge[];
  missing?: string[];
}

/** A node as drawn: an object, a set of replicas, or a collapsed group. */
export interface ViewNode {
  id: string;
  kind: string;
  name: string;
  namespace?: string;
  release?: string;
  health: Health;
  message?: string;
  /** Objects behind the node: 1 for an object, N for replicas or a group. */
  count: number;
  /** IDs of the server nodes it stands for. */
  members: string[];
  /** Hidden objects behind it (a Deployment's ReplicaSets, a replica set's
   * owner): the details panel reads their events too. */
  related?: string[];
  /** Set when the node is a collapsed group. */
  group?: GroupKind;
  /** Visual diff: what applying would do to this object. */
  change?: ChangeAction;
  /** Visual diff: changed objects behind a collapsed group. */
  changes?: number;
}

export type GroupKind = "namespace" | "release";

export interface ViewGroup {
  id: string;
  kind: GroupKind;
  label: string;
  parent?: string;
  health: Health;
  count: number;
  /** Visual diff: changed objects inside the group. */
  changes?: number;
}

export interface View {
  nodes: ViewNode[];
  edges: GraphEdge[];
  groups: ViewGroup[];
}

const rank: Record<Health, number> = { healthy: 0, unknown: 1, progressing: 2, unhealthy: 3 };

/** The worst of some healths; healthy when there are none. */
export const worst = (hs: Health[]): Health =>
  hs.reduce<Health>((w, h) => (rank[h] > rank[w] ? h : w), "healthy");

const dedupe = (edges: GraphEdge[]): GraphEdge[] => {
  const seen = new Set<string>();
  return edges.filter((e) => {
    const k = `${e.from}\n${e.to}\n${e.kind}`;
    if (e.from === e.to || seen.has(k)) return false;
    seen.add(k);
    return true;
  });
};

const remap = (edges: GraphEdge[], to: Map<string, string>): GraphEdge[] =>
  dedupe(edges.map((e) => ({ ...e, from: to.get(e.from) ?? e.from, to: to.get(e.to) ?? e.to })));

const isRS = (n: GraphNode) => n.group === "apps" && n.kind === "ReplicaSet";
const isDeployment = (n: GraphNode) => n.group === "apps" && n.kind === "Deployment";

/**
 * fold removes what makes the graph hard to read without hiding anything:
 * a Deployment's ReplicaSets are skipped (its Pods hang from the Deployment),
 * and the Pods of one owner become a single node with a count.
 */
export const fold = (g: Graph): View => {
  const byId = new Map(g.nodes.map((n) => [n.id, n]));
  const to = new Map<string, string>();

  // ReplicaSet of a Deployment -> the Deployment.
  for (const n of g.nodes) {
    const owner = n.owner ? byId.get(n.owner) : undefined;
    if (isRS(n) && owner && isDeployment(owner)) to.set(n.id, owner.id);
  }
  const ownerOf = (n: GraphNode) => (n.owner ? (to.get(n.owner) ?? n.owner) : undefined);

  // Pods of the same owner -> one replicas node.
  const replicas = new Map<string, GraphNode[]>();
  for (const n of g.nodes) {
    const owner = ownerOf(n);
    if (n.kind === "Pod" && !n.group && owner && byId.has(owner)) {
      const id = `pods:${owner}`;
      replicas.set(id, [...(replicas.get(id) ?? []), n]);
      to.set(n.id, id);
    }
  }

  // Objects folded into each Deployment.
  const folded = new Map<string, string[]>();
  for (const [from, into] of to) {
    if (!from.startsWith("apps/ReplicaSet/")) continue;
    folded.set(into, [...(folded.get(into) ?? []), from]);
  }

  const nodes: ViewNode[] = [];
  for (const n of g.nodes) {
    if (to.has(n.id)) continue;
    const rel = folded.get(n.id);
    nodes.push({
      ...(rel ? { related: rel } : {}),
      id: n.id,
      kind: n.kind,
      name: n.name,
      namespace: n.namespace,
      release: n.release,
      health: n.health,
      message: n.message,
      count: 1,
      members: [n.id],
      ...(n.change ? { change: n.change } : {}),
    });
  }
  for (const [id, pods] of replicas) {
    const owner = byId.get(id.slice("pods:".length))!;
    const bad = pods.find((p) => p.health !== "healthy" && p.message);
    nodes.push({
      id,
      kind: "Pod",
      name: owner.name,
      namespace: owner.namespace,
      release: owner.release ?? pods[0].release,
      health: worst(pods.map((p) => p.health)),
      message: bad ? `${bad.name}: ${bad.message}` : undefined,
      count: pods.length,
      members: pods.map((p) => p.id),
      related: [owner.id, ...(folded.get(owner.id) ?? [])],
    });
  }
  nodes.sort((a, b) => a.id.localeCompare(b.id));
  return { nodes, edges: remap(g.edges, to), groups: [] };
};

export const namespaceGroup = (ns: string) => `ns:${ns}`;
export const releaseGroup = (ns: string, release: string) => `rel:${ns}:${release}`;

/** The innermost group a node belongs to. */
const groupOf = (n: ViewNode): string | undefined =>
  n.namespace === undefined
    ? undefined
    : n.release
      ? releaseGroup(n.namespace, n.release)
      : namespaceGroup(n.namespace);

/**
 * group puts nodes in namespace groups, and the nodes of a Helm release in a
 * release group inside their namespace. Collapsed groups (by ID) become a
 * single node that stands for everything inside them.
 */
export const group = (v: View, collapsed: ReadonlySet<string>): View => {
  const groups = new Map<string, ViewGroup>();
  const members = new Map<string, ViewNode[]>();
  for (const n of v.nodes) {
    if (n.namespace === undefined) continue;
    const ns = namespaceGroup(n.namespace);
    if (!groups.has(ns))
      groups.set(ns, {
        id: ns,
        kind: "namespace",
        label: n.namespace,
        health: "healthy",
        count: 0,
      });
    members.set(ns, [...(members.get(ns) ?? []), n]);
    if (n.release) {
      const rel = releaseGroup(n.namespace, n.release);
      if (!groups.has(rel))
        groups.set(rel, {
          id: rel,
          kind: "release",
          label: n.release,
          parent: ns,
          health: "healthy",
          count: 0,
        });
      members.set(rel, [...(members.get(rel) ?? []), n]);
    }
  }
  for (const [id, ns] of members) {
    const g = groups.get(id)!;
    g.health = worst(ns.map((n) => n.health));
    g.count = ns.reduce((c, n) => c + n.count, 0);
    const changed = ns.filter((n) => n.change).length;
    if (changed) g.changes = changed;
  }

  // A node is replaced by the outermost collapsed group it is in.
  const to = new Map<string, string>();
  const shown = new Map<string, ViewNode>();
  for (const n of v.nodes) {
    let target: ViewGroup | undefined;
    for (let gid = groupOf(n); gid; gid = groups.get(gid)?.parent) {
      if (collapsed.has(gid)) target = groups.get(gid);
    }
    if (!target) {
      shown.set(n.id, n);
      continue;
    }
    to.set(n.id, target.id);
    if (!shown.has(target.id)) {
      const ms = members.get(target.id)!;
      shown.set(target.id, {
        id: target.id,
        kind: target.kind === "namespace" ? "Namespace" : "Release",
        name: target.label,
        namespace: target.kind === "release" ? ms[0].namespace : undefined,
        health: target.health,
        count: target.count,
        members: ms.flatMap((m) => m.members),
        group: target.kind,
        ...(target.changes ? { changes: target.changes } : {}),
      });
    }
  }

  // A collapsed group is drawn as a node, not as a container; groups inside a
  // collapsed one disappear.
  const hidden = (g: ViewGroup): boolean => {
    for (let id: string | undefined = g.id; id; id = groups.get(id)?.parent) {
      if (collapsed.has(id)) return true;
    }
    return false;
  };
  const visible = [...groups.values()].filter((g) => !hidden(g));
  return {
    nodes: [...shown.values()],
    edges: remap(v.edges, to),
    groups: visible.sort((a, b) => a.id.localeCompare(b.id)),
  };
};

/** The group a drawn node sits in (collapsed groups sit in their parent). */
export const containerOf = (n: ViewNode, groups: Map<string, ViewGroup>): string | undefined => {
  if (n.group === "namespace") return undefined;
  if (n.group === "release")
    return groups.has(`ns:${n.namespace}`) ? `ns:${n.namespace}` : undefined;
  const g = groupOf(n);
  if (g && groups.has(g)) return g;
  if (n.namespace !== undefined && groups.has(namespaceGroup(n.namespace)))
    return namespaceGroup(n.namespace);
  return undefined;
};

// ---- layout

export const NODE_W = 208;
export const NODE_H = 44;
export const GROUP_HEADER = 26;

export const layoutOptions: Record<string, string> = {
  "elk.algorithm": "layered",
  "elk.direction": "RIGHT",
  "elk.hierarchyHandling": "INCLUDE_CHILDREN",
  "elk.edgeRouting": "ORTHOGONAL",
  "elk.json.shapeCoords": "ROOT",
  "elk.json.edgeCoords": "ROOT",
  "elk.spacing.nodeNode": "16",
  "elk.layered.spacing.nodeNodeBetweenLayers": "40",
  "elk.spacing.componentComponent": "24",
  "elk.layered.considerModelOrder.strategy": "NODES_AND_EDGES",
};

const groupPadding = `[top=${GROUP_HEADER + 10},left=12,bottom=12,right=12]`;

/** toElk builds the ELK input: groups as nested containers, edges at the root. */
export const toElk = (v: View): ElkNode => {
  const groups = new Map(v.groups.map((g) => [g.id, g]));
  const elk = new Map<string, ElkNode>();
  const root: ElkNode = { id: "root", layoutOptions, children: [], edges: [] };
  for (const g of v.groups) {
    elk.set(g.id, { id: g.id, layoutOptions: { "elk.padding": groupPadding }, children: [] });
  }
  for (const g of v.groups) {
    const parent = g.parent && elk.get(g.parent);
    (parent || root).children!.push(elk.get(g.id)!);
  }
  for (const n of v.nodes) {
    const c = containerOf(n, groups);
    (c ? elk.get(c)! : root).children!.push({ id: n.id, width: NODE_W, height: NODE_H });
  }
  root.edges = v.edges.map((e, i): ElkExtendedEdge => ({
    id: `e${i}`,
    sources: [e.from],
    targets: [e.to],
  }));
  return root;
};

export interface Placed<T> {
  item: T;
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface PlacedEdge {
  edge: GraphEdge;
  d: string;
}

export interface Layout {
  nodes: Placed<ViewNode>[];
  groups: Placed<ViewGroup>[];
  edges: PlacedEdge[];
  width: number;
  height: number;
}

/** fromElk reads positions back (ELK ran with ROOT coordinates). */
export const fromElk = (v: View, out: ElkNode): Layout => {
  const pos = new Map<string, ElkNode>();
  const walk = (n: ElkNode) => {
    pos.set(n.id, n);
    n.children?.forEach(walk);
  };
  walk(out);
  const place = <T extends { id: string }>(item: T): Placed<T> => {
    const p = pos.get(item.id);
    return { item, x: p?.x ?? 0, y: p?.y ?? 0, w: p?.width ?? 0, h: p?.height ?? 0 };
  };
  const edges: PlacedEdge[] = [];
  (out.edges ?? []).forEach((e, i) => {
    const s = (e as ElkExtendedEdge).sections?.[0];
    if (!s) return;
    const pts = [s.startPoint, ...(s.bendPoints ?? []), s.endPoint];
    edges.push({ edge: v.edges[i], d: "M" + pts.map((p) => `${r(p.x)} ${r(p.y)}`).join(" L") });
  });
  return {
    // Outer groups first, so inner ones paint on top.
    groups: v.groups.map(place).sort((a, b) => (a.item.parent ? 1 : 0) - (b.item.parent ? 1 : 0)),
    nodes: v.nodes.map(place),
    edges,
    width: out.width ?? 0,
    height: out.height ?? 0,
  };
};

const r = (n: number) => Math.round(n * 10) / 10;

/** Short text for a node's second line: "3 pods", "12 objects". */
export const countLabel = (n: ViewNode): string => {
  if (n.group) return `${n.count} ${n.count === 1 ? "object" : "objects"}`;
  if (n.kind === "Pod" && n.id.startsWith("pods:"))
    return `${n.count} ${n.count === 1 ? "pod" : "pods"}`;
  return "";
};

/** Fits text into about `max` characters with an ASCII ellipsis. */
export const clip = (s: string, max: number): string =>
  s.length <= max ? s : s.slice(0, max - 3) + "...";
