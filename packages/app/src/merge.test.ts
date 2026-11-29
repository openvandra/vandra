import { create } from "@bufbuild/protobuf";
import { expect, it } from "vitest";
import {
  PairingSchema,
  PastSessionSchema,
  SessionSchema,
  SessionUsageSchema,
} from "./gen/vandra/app/v1/app_pb.ts";
import { mergePairings, mergeRows, mergeSessions, scopedId } from "./merge.ts";

const a = { key: "01".repeat(32), name: "First" };
const b = { key: "02".repeat(32), name: "Second" };

it("keeps identical ids on different Nodes distinct without rewriting command ids", () => {
  const rows = mergeRows([
    { node: a, rows: [{ id: "same" }] },
    { node: b, rows: [{ id: "same" }] },
  ]);
  expect(rows.map((r) => r.id)).toEqual([scopedId(a.key, "same"), scopedId(b.key, "same")]);
  expect(rows.map((r) => r.row.id)).toEqual(["same", "same"]);
  expect(rows.map((r) => r.node.name)).toEqual(["First", "Second"]);
});

it("sorts sessions by native activity with creation as the floor and scopes history by Node and agent", () => {
  const old = create(SessionSchema, {
    id: "old",
    agent: "agent",
    native: "thread",
    createdMs: 10n,
  });
  const recent = create(SessionSchema, { id: "recent", createdMs: 20n });
  const history = [create(PastSessionSchema, { agent: "agent", native: "thread", updatedMs: 30n })];
  const rows = mergeSessions([
    { node: a, rows: [old], history, usage: [] },
    { node: b, rows: [old, recent], history: [], usage: [] },
  ]);
  expect(rows.map((r) => r.id)).toEqual([
    scopedId(a.key, "old"),
    scopedId(b.key, "recent"),
    scopedId(b.key, "old"),
  ]);
  expect(rows.map((r) => r.active)).toEqual([30n, 20n, 10n]);
});

it("merges pairings oldest first, drops expired requests and retains the command destination", () => {
  const pairing = (startedMs: bigint, expiresMs: bigint) =>
    create(PairingSchema, { id: "same", startedMs, expiresMs });
  const rows = mergePairings(
    [
      { node: a, rows: [pairing(5n, 30n)] },
      { node: b, rows: [pairing(1n, 30n), { ...pairing(0n, 10n), id: "expired" }] },
    ],
    10,
  );
  expect(rows.map((r) => r.node.key)).toEqual([b.key, a.key]);
  expect(rows[0]!.row.id).toBe("same");
});

it("uses newer usage activity while native history is still behind", () => {
  const rows = mergeSessions([
    {
      node: a,
      rows: [
        create(SessionSchema, { id: "old", agent: "test-agent", native: "thread", createdMs: 10n }),
        create(SessionSchema, { id: "recent", createdMs: 20n }),
      ],
      history: [],
      usage: [
        create(SessionUsageSchema, { agent: "test-agent", native: "thread", updatedMs: 30n }),
      ],
    },
  ]);
  expect(rows.map((r) => r.row.id)).toEqual(["old", "recent"]);
});
