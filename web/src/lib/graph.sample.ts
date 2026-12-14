// A small cluster in the shape /api/graph/events sends: the styleguide draws
// it, and the unit tests use it.
import type { Plan } from "./diff";
import type { Graph, GraphNode, Health } from "./graph";

const n = (
  group: string,
  kind: string,
  namespace: string,
  name: string,
  health: Health = "healthy",
  extra: Partial<GraphNode> = {},
): GraphNode => ({
  id: `${group || "core"}/${kind}/${namespace}/${name}`,
  ...(group ? { group } : {}),
  kind,
  namespace,
  name,
  health,
  ...extra,
});

const web = { release: "shop/web" };
const dep = "apps/Deployment/shop/web";
const rs = "apps/ReplicaSet/shop/web-5d8f";
const pod = (name: string, health: Health = "healthy", message?: string) =>
  n("", "Pod", "shop", name, health, { ...web, owner: rs, ...(message ? { message } : {}) });

export const sample: Graph = {
  nodes: [
    n("apps", "Deployment", "shop", "web", "progressing", {
      ...web,
      message: "Deployment not Available",
    }),
    n("apps", "ReplicaSet", "shop", "web-5d8f", "progressing", { ...web, owner: dep }),
    pod("web-5d8f-a"),
    pod("web-5d8f-b"),
    pod("web-5d8f-c", "progressing", "Pod phase not available"),
    n("", "Service", "shop", "web", "healthy", web),
    n("", "PersistentVolumeClaim", "shop", "uploads", "healthy", web),
    n("networking.k8s.io", "Ingress", "shop", "web"),
    n("gateway.networking.k8s.io", "HTTPRoute", "shop", "web"),
    n("apps", "StatefulSet", "shop", "db", "unhealthy", { message: "Ready: 0/1" }),
    n("", "Pod", "shop", "db-0", "unhealthy", {
      owner: "apps/StatefulSet/shop/db",
      message: "Back-off restarting failed container",
    }),
    n("", "Service", "shop", "db"),
    n("gateway.networking.k8s.io", "Gateway", "infra", "public"),
    n("apps", "Deployment", "kube-system", "coredns"),
    n("apps", "ReplicaSet", "kube-system", "coredns-b665", "healthy", {
      owner: "apps/Deployment/kube-system/coredns",
    }),
    n("", "Pod", "kube-system", "coredns-b665-x", "healthy", {
      owner: "apps/ReplicaSet/kube-system/coredns-b665",
    }),
    n("", "Service", "kube-system", "kube-dns"),
  ],
  edges: [
    { from: dep, to: rs, kind: "owns" },
    { from: rs, to: "core/Pod/shop/web-5d8f-a", kind: "owns" },
    { from: rs, to: "core/Pod/shop/web-5d8f-b", kind: "owns" },
    { from: rs, to: "core/Pod/shop/web-5d8f-c", kind: "owns" },
    { from: "core/Service/shop/web", to: "core/Pod/shop/web-5d8f-a", kind: "routes" },
    { from: "core/Service/shop/web", to: "core/Pod/shop/web-5d8f-b", kind: "routes" },
    { from: "core/Service/shop/web", to: "core/Pod/shop/web-5d8f-c", kind: "routes" },
    {
      from: "core/Pod/shop/web-5d8f-a",
      to: "core/PersistentVolumeClaim/shop/uploads",
      kind: "mounts",
    },
    { from: "networking.k8s.io/Ingress/shop/web", to: "core/Service/shop/web", kind: "routes" },
    {
      from: "gateway.networking.k8s.io/HTTPRoute/shop/web",
      to: "core/Service/shop/web",
      kind: "routes",
    },
    {
      from: "gateway.networking.k8s.io/Gateway/infra/public",
      to: "gateway.networking.k8s.io/HTTPRoute/shop/web",
      kind: "routes",
    },
    { from: "apps/StatefulSet/shop/db", to: "core/Pod/shop/db-0", kind: "owns" },
    { from: "core/Service/shop/db", to: "core/Pod/shop/db-0", kind: "routes" },
    {
      from: "apps/Deployment/kube-system/coredns",
      to: "apps/ReplicaSet/kube-system/coredns-b665",
      kind: "owns",
    },
    {
      from: "apps/ReplicaSet/kube-system/coredns-b665",
      to: "core/Pod/kube-system/coredns-b665-x",
      kind: "owns",
    },
    {
      from: "core/Service/kube-system/kube-dns",
      to: "core/Pod/kube-system/coredns-b665-x",
      kind: "routes",
    },
  ],
};

/** A plan for the sample (/api/diff): the web Deployment changes, a new
 * ConfigMap is mounted, the uploads claim goes away. */
export const samplePlan: Plan = {
  stack: "shop",
  at: "2026-12-13T10:00:00Z",
  releases: [
    {
      id: "shop/web",
      install: false,
      changes: [
        {
          action: "update",
          group: "apps",
          version: "v1",
          kind: "Deployment",
          namespace: "shop",
          name: "web",
          diff:
            "--- live\n+++ after apply\n@@ -12,7 +12,7 @@\n spec:\n   progressDeadlineSeconds: 600\n" +
            "-  replicas: 3\n+  replicas: 4\n   revisionHistoryLimit: 10\n",
        },
        {
          action: "create",
          group: "",
          version: "v1",
          kind: "ConfigMap",
          namespace: "shop",
          name: "web-settings",
          diff: "--- live\n+++ after apply\n@@ -0,0 +1,3 @@\n+apiVersion: v1\n+data:\n+  level: info\n",
        },
        {
          action: "delete",
          group: "",
          version: "v1",
          kind: "PersistentVolumeClaim",
          namespace: "shop",
          name: "uploads",
          diff: "--- live\n+++ after apply\n@@ -1,2 +0,0 @@\n-apiVersion: v1\n-kind: PersistentVolumeClaim\n",
        },
      ],
    },
    { id: "shop/legacy", install: false, orphan: true, changes: [] },
  ],
  graph: {
    nodes: [
      n("apps", "Deployment", "shop", "web", "unknown", web),
      n("", "ConfigMap", "shop", "web-settings", "unknown", web),
      n("", "Service", "shop", "web", "unknown", web),
    ],
    edges: [{ from: dep, to: "core/ConfigMap/shop/web-settings", kind: "mounts" }],
  },
};
