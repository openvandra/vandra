import { create, toBinary } from "@bufbuild/protobuf";
import { SharedSchema, ShareLevel } from "@vandra/app";
import { expect, test, vi } from "vitest";
import type { NodeClient } from "../node/nodes.ts";
import type { GuestConnections } from "./guestConnection.ts";
import { SharedRows } from "./sharedRows.ts";

test("shared rows merge across Nodes, follow guest reachability, and drop removed Nodes", () => {
  const shared = create(SharedSchema, {
    id: new Uint8Array(16).fill(1),
    grant: { title: "Synthetic conversation", level: ShareLevel.VIEW },
    reach: {},
  });
  const close = vi.fn();
  const node = (key: string) =>
    ({
      entry: { key },
      client: {
        mirror: () => ({ rows: () => [{ data: toBinary(SharedSchema, shared) }], close }),
      },
    }) as unknown as NodeClient;
  let state: "connected" | "disconnected" | undefined;
  let changed = () => {};
  const unwatch = vi.fn();
  const guests = {
    state: () => state,
    subscribe: (listener: () => void) => {
      changed = listener;
      return unwatch;
    },
  } as unknown as GuestConnections;
  const rows = new SharedRows(guests);
  rows.update([node("a"), node("b")]);
  expect(rows.snapshot()).toHaveLength(1);
  expect(rows.snapshot()[0]).toMatchObject({ nodes: ["a", "b"], state: "unknown" });
  state = "connected";
  changed();
  expect(rows.snapshot()[0]!.state).toBe("reachable");
  state = "disconnected";
  changed();
  expect(rows.snapshot()[0]!.state).toBe("offline");
  rows.update([node("b")]);
  expect(close).toHaveBeenCalledOnce();
  expect(rows.snapshot()[0]!.nodes).toEqual(["b"]);
  rows.close();
  expect(unwatch).toHaveBeenCalledOnce();
});
