import { create } from "@bufbuild/protobuf";
import { AuditEventSchema, AuditKind, SharedSchema, ShareSchema, ShareState } from "@vandra/app";
import { expect, test } from "nsh/test";
import { filterAudit, guestActivity, sharePersonKey, sharingStats } from "./sharing.ts";

test("sharing statistics exclude expired incoming and distinguish anonymous shares", () => {
  const shares = [1, 2].map((id) => ({
    node: "linux-box",
    row: create(ShareSchema, {
      id: new Uint8Array([id]),
      anonymous: true,
      session: "sample",
      state: ShareState.ACTIVE,
    }),
  }));
  const incoming = [
    {
      id: "sample",
      nodes: ["linux-box"],
      state: "unknown" as const,
      shared: create(SharedSchema, {
        reach: { network: new Uint8Array([1]) },
        grant: { expiresMs: 100n, session: "sample" },
      }),
    },
  ];
  const stats = sharingStats(shares, incoming, 200);
  expect(stats.peopleByMe).toBe(2);
  expect(stats.conversationsByMe).toBe(1);
  expect(stats.peopleWithMe).toBe(0);
  expect(stats.conversationsWithMe).toBe(0);
});

test("activity filters distinguish anonymous shares and Node sessions", () => {
  const shares = [1, 2].map((id) => ({
    node: "linux-box",
    row: create(ShareSchema, { id: new Uint8Array([id]), anonymous: true }),
  }));
  const events = [1, 2].map((id) => ({
    node: "linux-box",
    row: create(AuditEventSchema, {
      id: String(id),
      session: "sample",
      share: new Uint8Array([id]),
      kind: AuditKind.GUEST_SENT,
    }),
  }));
  expect(
    filterAudit(events, shares, { person: sharePersonKey("linux-box", shares[0]!.row) }).map(
      (entry) => entry.row.id,
    ),
  ).toEqual(["1"]);
  expect(filterAudit(events, shares, { node: "other", session: "sample" })).toHaveLength(0);
});

test("guest activity counts distinct anonymous guests and recent events", () => {
  const now = new Date(2026, 0, 3, 12).getTime();
  const shares = [1, 2].map((id) => ({
    node: "linux-box",
    row: create(ShareSchema, {
      id: new Uint8Array([id]),
      anonymous: true,
      state: ShareState.ACTIVE,
    }),
  }));
  const events = [
    {
      node: "linux-box",
      row: create(AuditEventSchema, {
        id: "event",
        atMs: BigInt(now),
        kind: AuditKind.GUEST_SENT,
        guest: { anonymous: true, share: new Uint8Array([1]) },
      }),
    },
  ];
  const result = guestActivity(shares, events, now);
  expect(result.people).toHaveLength(2);
  expect(result.people[0]!.turns).toBe(1);
  expect(result.people[0]!.anonymous).toBe(true);
  expect(result.days.at(-1)!.turns).toBe(1);
});
