import { create, toBinary } from "@bufbuild/protobuf";
import { QueuedMessageSchema, SharedSchema, ShareLevel } from "@vandra/app";
import { expect, test, vi } from "vitest";
import type { NodeClient } from "../node/nodes.ts";
import type { GuestConnections } from "./guestConnection.ts";
import { SharedRows } from "./sharedRows.ts";
import { beginEdit, currentEdits, editKey, sharedEditNode } from "./translationEdits.ts";

test("shared rows merge across Nodes, follow guest reachability, and drop removed Nodes", () => {
  const shared = create(SharedSchema, {
    id: new Uint8Array(16).fill(1),
    grant: { title: "Synthetic conversation", level: ShareLevel.VIEW },
    reach: {},
  });
  const close = vi.fn();
  let present = true;
  let removed: (changes: { removed: string[] }) => void;
  const node = (key: string) =>
    ({
      entry: { key },
      client: {
        mirror: (_name: string, listener: typeof removed) => {
          removed = listener;
          return { rows: () => (present ? [{ data: toBinary(SharedSchema, shared) }] : []), close };
        },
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
  const key = editKey(sharedEditNode(shared), "one", 1n);
  beginEdit(key, create(QueuedMessageSchema, { id: 1n, translation: { attempt: "first" } }));
  state = "disconnected";
  changed();
  expect(rows.snapshot()[0]!.state).toBe("offline");
  rows.update([node("b")]);
  expect(close).toHaveBeenCalledOnce();
  expect(rows.snapshot()[0]!.nodes).toEqual(["b"]);
  expect(currentEdits().has(key)).toBe(true);
  present = false;
  removed!({ removed: [rows.snapshot()[0]!.id] });
  expect(currentEdits().has(key)).toBe(false);
  rows.close();
  expect(unwatch).toHaveBeenCalledOnce();
});
