import { describe, expect, test } from "vite-plus/test";
import { changeId, diffLines, inSync, overlay, summarize, type Plan } from "./diff";
import { fold, group, namespaceGroup, releaseGroup } from "./graph";
import { sample, samplePlan } from "./graph.sample";

describe("visual diff", () => {
  test("summarizes a plan", () => {
    const s = summarize(samplePlan);
    expect(s).toEqual({
      create: 1,
      update: 1,
      delete: 1,
      install: [],
      orphans: ["shop/legacy"],
      skipped: [],
    });
    expect(inSync(s)).toBe(false);
    const empty: Plan = { ...samplePlan, releases: [{ id: "a/b", install: false, changes: null }] };
    expect(inSync(summarize(empty))).toBe(true);
  });

  test("lists skipped releases without counting them as changes", () => {
    const reason = "the cluster runs the Traefik bundled with k3s";
    const p: Plan = {
      ...samplePlan,
      releases: [{ id: "traefik/traefik", install: false, skipped: reason, changes: [] }],
    };
    const s = summarize(p);
    expect(s.skipped).toEqual([{ id: "traefik/traefik", reason }]);
    expect(inSync(s)).toBe(true);
  });

  test("uses graph node IDs", () => {
    expect(changeId({ group: "", kind: "Service", namespace: "a", name: "b" })).toBe(
      "core/Service/a/b",
    );
    expect(changeId({ group: "rbac.authorization.k8s.io", kind: "ClusterRole", name: "r" })).toBe(
      "rbac.authorization.k8s.io/ClusterRole//r",
    );
  });

  test("marks changed objects and adds the ones that would be created", () => {
    const g = overlay(sample, samplePlan);
    const byId = new Map(g.nodes.map((n) => [n.id, n]));
    expect(byId.get("apps/Deployment/shop/web")!.change).toBe("update");
    // Live health is kept for objects that exist.
    expect(byId.get("apps/Deployment/shop/web")!.health).toBe("progressing");
    expect(byId.get("core/PersistentVolumeClaim/shop/uploads")!.change).toBe("delete");
    expect(byId.get("core/ConfigMap/shop/web-settings")).toMatchObject({
      change: "create",
      health: "unknown",
      release: "shop/web",
    });
    // Unchanged objects of the plan graph are not duplicated.
    expect(g.nodes.filter((n) => n.id === "core/Service/shop/web")).toHaveLength(1);
    expect(byId.get("core/Service/shop/web")!.change).toBeUndefined();
    expect(g.edges).toContainEqual({
      from: "apps/Deployment/shop/web",
      to: "core/ConfigMap/shop/web-settings",
      kind: "mounts",
      planned: true,
    });
    expect(g.nodes).toHaveLength(sample.nodes.length + 1);
  });

  test("a create for an object that already exists shows as an update", () => {
    const plan: Plan = {
      ...samplePlan,
      releases: [
        {
          id: "shop/web",
          install: false,
          changes: [{ ...samplePlan.releases[0].changes![1], kind: "Service", name: "web" }],
        },
      ],
    };
    const g = overlay(sample, plan);
    expect(g.nodes.find((n) => n.id === "core/Service/shop/web")!.change).toBe("update");
    expect(g.nodes).toHaveLength(sample.nodes.length);
  });

  test("changes survive folding and are counted on groups", () => {
    const g = overlay(sample, samplePlan);
    const open = group(fold(g), new Set());
    expect(open.groups.find((x) => x.id === releaseGroup("shop", "shop/web"))!.changes).toBe(3);
    expect(open.groups.find((x) => x.id === namespaceGroup("shop"))!.changes).toBe(3);
    expect(
      open.groups.find((x) => x.id === namespaceGroup("kube-system"))!.changes,
    ).toBeUndefined();
    const shut = group(fold(g), new Set([namespaceGroup("shop")]));
    expect(shut.nodes.find((n) => n.id === namespaceGroup("shop"))!.changes).toBe(3);
  });

  test("splits a unified diff into colored lines", () => {
    const lines = diffLines(samplePlan.releases[0].changes![0].diff);
    expect(lines.map((l) => l.kind)).toEqual([
      "file",
      "file",
      "hunk",
      "ctx",
      "ctx",
      "del",
      "add",
      "ctx",
    ]);
  });
});
