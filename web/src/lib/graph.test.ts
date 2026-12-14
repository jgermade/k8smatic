import ELK from "elkjs/lib/elk.bundled.js";
import { describe, expect, test } from "vite-plus/test";
import {
  countLabel,
  fold,
  fromElk,
  group,
  namespaceGroup,
  releaseGroup,
  toElk,
  worst,
  type Graph,
} from "./graph";
import { sample } from "./graph.sample";

describe("fold", () => {
  test("hangs a Deployment's Pods from it and counts replicas", () => {
    const v = fold(sample);
    const ids = v.nodes.map((n) => n.id);
    expect(ids).not.toContain("apps/ReplicaSet/shop/web-5d8f");
    const pods = v.nodes.find((n) => n.id === "pods:apps/Deployment/shop/web")!;
    expect(pods).toMatchObject({ kind: "Pod", name: "web", count: 3, health: "progressing" });
    expect(pods.message).toContain("web-5d8f-c");
    expect(countLabel(pods)).toBe("3 pods");
    // Its events also come from the owner and the hidden ReplicaSet.
    expect(pods.related).toEqual(["apps/Deployment/shop/web", "apps/ReplicaSet/shop/web-5d8f"]);
    expect(v.nodes.find((n) => n.id === "apps/Deployment/shop/web")!.related).toEqual([
      "apps/ReplicaSet/shop/web-5d8f",
    ]);
    expect(v.edges).toContainEqual({
      from: "apps/Deployment/shop/web",
      to: "pods:apps/Deployment/shop/web",
      kind: "owns",
    });
    // Three Service -> Pod edges become one.
    expect(
      v.edges.filter((e) => e.from === "core/Service/shop/web" && e.kind === "routes"),
    ).toHaveLength(1);
  });

  test("keeps a ReplicaSet that has no Deployment, and lone Pods", () => {
    const g: Graph = {
      nodes: [
        {
          id: "apps/ReplicaSet/a/rs",
          group: "apps",
          kind: "ReplicaSet",
          namespace: "a",
          name: "rs",
          health: "healthy",
        },
        {
          id: "core/Pod/a/p",
          kind: "Pod",
          namespace: "a",
          name: "p",
          health: "healthy",
          owner: "apps/ReplicaSet/a/rs",
        },
        { id: "core/Pod/a/solo", kind: "Pod", namespace: "a", name: "solo", health: "unhealthy" },
      ],
      edges: [{ from: "apps/ReplicaSet/a/rs", to: "core/Pod/a/p", kind: "owns" }],
    };
    const v = fold(g);
    expect(v.nodes.map((n) => n.id)).toEqual([
      "apps/ReplicaSet/a/rs",
      "core/Pod/a/solo",
      "pods:apps/ReplicaSet/a/rs",
    ]);
    expect(v.edges).toEqual([
      { from: "apps/ReplicaSet/a/rs", to: "pods:apps/ReplicaSet/a/rs", kind: "owns" },
    ]);
  });
});

describe("group", () => {
  test("nests release groups in namespaces", () => {
    const v = group(fold(sample), new Set());
    expect(v.groups.map((g) => [g.id, g.parent])).toEqual([
      ["ns:infra", undefined],
      ["ns:kube-system", undefined],
      ["ns:shop", undefined],
      ["rel:shop:shop/web", "ns:shop"],
    ]);
    const rel = v.groups.find((g) => g.id === releaseGroup("shop", "shop/web"))!;
    expect(rel.health).toBe("progressing");
  });

  test("a collapsed group becomes one node and takes its edges", () => {
    const v = group(fold(sample), new Set([releaseGroup("shop", "shop/web")]));
    const node = v.nodes.find((n) => n.id === "rel:shop:shop/web")!;
    expect(node).toMatchObject({ group: "release", name: "shop/web", health: "progressing" });
    expect(node.count).toBe(6); // deployment, 3 pods, service, pvc
    expect(countLabel(node)).toBe("6 objects");
    expect(v.groups.map((g) => g.id)).not.toContain("rel:shop:shop/web");
    // The Ingress is outside the release: its edge now ends at the group.
    expect(v.edges).toContainEqual({
      from: "networking.k8s.io/Ingress/shop/web",
      to: "rel:shop:shop/web",
      kind: "routes",
    });
    // Edges inside the group are gone.
    expect(v.edges.every((e) => e.from !== e.to)).toBe(true);
  });

  test("collapsing a namespace hides the groups inside it", () => {
    const v = group(fold(sample), new Set([namespaceGroup("shop")]));
    expect(v.groups.map((g) => g.id)).toEqual(["ns:infra", "ns:kube-system"]);
    expect(v.nodes.filter((n) => n.namespace === "shop" && !n.group)).toEqual([]);
    // The Gateway in infra now routes to the shop namespace node.
    expect(v.edges).toContainEqual({
      from: "gateway.networking.k8s.io/Gateway/infra/public",
      to: "ns:shop",
      kind: "routes",
    });
  });
});

test("worst picks the most serious health", () => {
  expect(worst([])).toBe("healthy");
  expect(worst(["healthy", "unknown"])).toBe("unknown");
  expect(worst(["progressing", "unhealthy", "healthy"])).toBe("unhealthy");
});

test("ELK places every node inside its groups", async () => {
  const v = group(fold(sample), new Set());
  const out = fromElk(v, await new ELK().layout(toElk(v)));
  expect(out.nodes).toHaveLength(v.nodes.length);
  expect(out.edges).toHaveLength(v.edges.length);
  const groups = new Map(out.groups.map((g) => [g.item.id, g]));
  for (const n of out.nodes) {
    const g = n.item.namespace && !n.item.group ? groups.get(`ns:${n.item.namespace}`) : undefined;
    if (!g) continue;
    expect(n.x).toBeGreaterThanOrEqual(g.x);
    expect(n.y).toBeGreaterThanOrEqual(g.y);
    expect(n.x + n.w).toBeLessThanOrEqual(g.x + g.w);
    expect(n.y + n.h).toBeLessThanOrEqual(g.y + g.h);
  }
  for (const e of out.edges) expect(e.d).toMatch(/^M[\d.]+ [\d.]+( L[\d.]+ [\d.]+)+$/);
  // Outer groups paint first.
  expect(out.groups.at(-1)!.item.kind).toBe("release");
});
