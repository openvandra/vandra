import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import { RouterSettingsSchema, SaveRouterSchema } from "./gen/vandra/app/v1/router_pb.ts";
import {
  decodeRouterSettings,
  effectiveRouter,
  encodeRouterSave,
  routerBindings,
} from "./router.ts";
import { uriNodeId } from "./uri.ts";

const a = uriNodeId("01".repeat(16));
const b = uriNodeId("02".repeat(16));
function roundTrip(choice: string | Record<string, string>) {
  const saved = fromBinary(SaveRouterSchema, encodeRouterSave(choice));
  expect(saved.confirm).toBe(typeof choice !== "string");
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
