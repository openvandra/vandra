import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import { RouterSettingsSchema, SaveRouterSchema } from "./gen/vandra/app/v1/router_pb.ts";
import {
  decodeRouterSettings,
  effectiveRouter,
  encodeRouterSave,
  isNetworkRouter,
  previewRouter,
  removeRouterBinding,
  routerBindings,
  routerChoice,
} from "./router.ts";
import { uriNodeId } from "./uri.ts";

const a = uriNodeId("01".repeat(16));
const b = uriNodeId("02".repeat(16));
function roundTrip(choice: string | Record<string, string>) {
  const saved = fromBinary(SaveRouterSchema, encodeRouterSave(choice, true));
  expect(saved.confirm).toBe(true);
  expect(saved.router).toBe(typeof choice === "string" ? choice : "");
  return decodeRouterSettings(
    toBinary(
      RouterSettingsSchema,
      create(RouterSettingsSchema, {
        explicitDefault: true,
        router: saved.router,
        nodes: saved.nodes,
      }),
    ),
  );
}

test("a local binding resolves on its own Node", () => {
  const held = roundTrip(routerBindings(undefined, a, [a], "cost"));
  expect(held.nodes).toEqual({ [a]: `cost@${a}` });
  expect(effectiveRouter(held, a)).toBe("cost");
  expect(effectiveRouter(held, b)).toBe("Unbound");
});

test("a confirmed table preserves the other Nodes' routes", () => {
  const first = roundTrip(routerBindings(undefined, a, [a, b], "cost"));
  expect(effectiveRouter(first, b)).toBe("sticky");
  const second = roundTrip(routerBindings(first, b, [a, b], "fast"));
  expect(effectiveRouter(second, a)).toBe("cost");
  expect(effectiveRouter(second, b)).toBe("fast");
  expect(effectiveRouter(roundTrip("manual"), a)).toBe("manual");
});

test("changing one Node to Sticky keeps every other binding", () => {
  const held = roundTrip({ [a]: `cost@${a}`, [b]: `fast@${b}` });
  const choice = routerChoice(held, a, [a, b], "sticky");
  expect(roundTrip(choice).nodes).toEqual({ [a]: "sticky", [b]: `fast@${b}` });
  expect(held.nodes[a]).toBe(`cost@${a}`);
});

test("Network replacements preview the entire table and require confirmation", () => {
  const held = roundTrip({ [a]: `cost@${a}`, [b]: `fast@${b}` });
  for (const id of ["manual", "sticky"]) {
    const preview = previewRouter(held, [a], id);
    expect(preview.network).toBe(true);
    expect(preview.changes.map(({ node, from, to }) => [node, from, to])).toEqual([
      [a, `cost@${a}`, id],
      [b, `fast@${b}`, id],
    ]);
    expect(() => encodeRouterSave(preview.choice, false)).toThrow();
    expect(roundTrip(preview.choice).nodes).toEqual({});
  }
});

test("a departed Node stays in the preview until explicitly removed", () => {
  const held = roundTrip({ [a]: "sticky", [b]: `fast@${b}` });
  const rows = routerBindings(held, a, [a], "cost");
  const preview = previewRouter(held, [a], rows);
  expect(preview.changes.filter((row) => row.removable).map((row) => row.node)).toEqual([b]);
  const cleaned = removeRouterBinding(rows, b);
  expect(previewRouter(held, [a], cleaned).changes.find((row) => row.node === b)?.to).toBe(
    "Unbound",
  );
  expect(roundTrip(cleaned).nodes).toEqual({ [a]: `cost@${a}` });
  expect(() => encodeRouterSave({}, true)).toThrow();
});

test("manifest router identity survives Network and per-Node changes", () => {
  const ids = ["sample-route"] as const;
  expect(isNetworkRouter({ id: ids[0], networkInstance: true })).toBe(true);
  expect(isNetworkRouter({ id: "sticky", networkInstance: false })).toBe(false);
  expect(routerChoice(undefined, a, [a, b], ids[0], ids)).toBe("sample-route");
  const held = roundTrip(routerChoice(undefined, a, [a, b], "cost", ids));
  expect(held.nodes).toEqual({ [a]: `cost@${a}`, [b]: "sample-route" });
  expect(routerChoice(held, a, [a, b], ids[0], ids)).toEqual({
    [a]: "sample-route",
    [b]: "sample-route",
  });
});

test("creating a table with multiple Network routers preserves the selected default", () => {
  const ids = ["first", "second"];
  expect(routerBindings(undefined, a, [a, b], "cost", ids)).toEqual({ [a]: `cost@${a}` });
  expect(routerBindings(roundTrip("second"), a, [a, b], "cost", ids)[b]).toBe("second");
});
