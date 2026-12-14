import { describe, expect, test } from "vite-plus/test";
import {
  available,
  canRollBackTo,
  objectOf,
  parseReplicas,
  previousGood,
  type Revision,
} from "./actions";
import { fold, group, namespaceGroup } from "./graph";
import { sample } from "./graph.sample";

const view = fold(sample);
const node = (id: string) => view.nodes.find((n) => n.id === id)!;

describe("node actions", () => {
  test("parses node IDs", () => {
    expect(objectOf("core/Pod/shop/web-1")).toEqual({
      group: "",
      kind: "Pod",
      namespace: "shop",
      name: "web-1",
    });
    expect(objectOf("apps/Deployment/shop/web").group).toBe("apps");
  });

  test("offers what fits the node", () => {
    expect(available(node("apps/Deployment/shop/web"))).toMatchObject({
      restart: true,
      scale: true,
    });
    expect(available(node("apps/StatefulSet/shop/db"))).toMatchObject({
      restart: true,
      scale: true,
    });
    expect(available(node("core/Service/shop/web"))).toEqual({
      restart: false,
      scale: false,
      pods: [],
    });
    // A replicas node: delete one of its Pods, no workload actions.
    const pods = available(node("pods:apps/Deployment/shop/web"));
    expect(pods.workload).toBeUndefined();
    expect(pods.pods.map((p) => p.name)).toEqual(["web-5d8f-a", "web-5d8f-b", "web-5d8f-c"]);
    // A collapsed group, or an object not created yet: nothing.
    const shut = group(view, new Set([namespaceGroup("shop")]));
    expect(available(shut.nodes.find((n) => n.id === namespaceGroup("shop"))!).pods).toEqual([]);
    expect(available({ ...node("apps/Deployment/shop/web"), change: "create" }).restart).toBe(
      false,
    );
  });

  test("checks replicas", () => {
    expect(parseReplicas(" 3 ")).toBe(3);
    expect(parseReplicas("0")).toBe(0);
    for (const bad of ["", "-1", "2.5", "1e2", "101", "x"]) expect(parseReplicas(bad)).toBeNull();
  });
});

describe("rollback", () => {
  const rev = (revision: number, status: string, stack = true): Revision => ({
    revision,
    status,
    stack,
    chart: "web-0.1.0",
    updated: "2026-12-13T10:00:00Z",
  });
  const revs = [
    rev(1, "superseded", false),
    rev(2, "superseded"),
    rev(3, "failed"),
    rev(4, "deployed"),
  ];

  test("defaults to the last good revision before the current", () => {
    expect(previousGood(revs)?.revision).toBe(2);
    expect(previousGood([rev(1, "deployed")])).toBeNull();
  });

  test("allows only good revisions of the stack that are not current", () => {
    expect(revs.map((r) => canRollBackTo(r, revs))).toEqual([false, true, false, false]);
  });
});
