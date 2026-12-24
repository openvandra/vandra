import { create } from "@bufbuild/protobuf";
import {
  AuditEventSchema,
  AuditKind,
  ItemSchema,
  SharedSchema,
  ShareLevel,
  ShareSchema,
  ShareState,
} from "@vandra/app";
import { expect, test } from "vitest";
import type { SharedRow } from "./sharedRows.ts";
import { shareQrAvailable } from "./shareQr.ts";
import {
  auditLabel,
  filterAudit,
  guestPersonKey,
  inviteScope,
  selectedIds,
  shareDay,
  shareHex,
  sharePersonKey,
  shareValidation,
  sharingStats,
  toggleShareSelection,
} from "./sharing.ts";

const items = [
  create(ItemSchema, { id: "u1", kind: { case: "user", value: { text: "one" } } }),
  create(ItemSchema, { id: "a1", kind: { case: "agent", value: { text: "two" } } }),
  create(ItemSchema, { id: "u2", kind: { case: "user", value: { text: "three" } } }),
];
test("selection preserves transcript order and excludes invalid picks and from anchors", () => {
  expect(inviteScope({ kind: "pick", ids: ["u2", "u1"] }, items)).toMatchObject({
    case: "pick",
    value: { ids: ["u1", "u2"] },
  });
  expect(inviteScope({ kind: "range", ids: ["u2", "u1"] }, items)).toMatchObject({
    case: "range",
    value: { first: "u1", last: "u2" },
  });
  expect(inviteScope({ kind: "from", id: "u1" }, items)).toEqual({ case: "from", value: "u1" });
  expect(selectedIds(items, ["u2", "u1"], "range")).toEqual(["u1", "a1", "u2"]);
  for (const scope of [
    { kind: "pick", ids: [] },
    { kind: "pick", ids: ["missing"] },
    { kind: "from", id: "a1" },
  ] as const)
    expect(() => inviteScope(scope as Parameters<typeof inviteScope>[0], items)).toThrow();
});
test("elevated levels require a future expiry within seven days and whole scope", () => {
  for (const level of [ShareLevel.APPROVE, ShareLevel.MANAGE]) {
    expect(shareValidation(level, 0n, { kind: "whole" }, 100)).toBe("share.invalidExpiry");
    expect(shareValidation(level, BigInt(100 + 7 * shareDay + 1), { kind: "whole" }, 100)).toBe(
      "share.invalidExpiry",
    );
    expect(
      shareValidation(level, BigInt(100 + 7 * shareDay), { kind: "whole" }, 100),
    ).toBeUndefined();
  }
  expect(shareValidation(ShareLevel.MESSAGE, 0n, { kind: "from", id: "u1" }, 100)).toBe(
    "share.wholeRequired",
  );
  expect(shareValidation(ShareLevel.VIEW, 99n, { kind: "whole" }, 100)).toBe("share.invalidExpiry");
});
test("stats count Networks and conversations once and audit filters remain Node-specific", () => {
  const now = Date.now();
  const network = Uint8Array.of(1);
  const shares = [
    {
      node: "one",
      row: create(ShareSchema, {
        id: Uint8Array.of(2),
        session: "s",
        grantee: network,
        state: ShareState.ACTIVE,
        guests: 2,
        expiresMs: BigInt(now + shareDay),
      }),
    },
    {
      node: "one",
      row: create(ShareSchema, { session: "s", grantee: network, state: ShareState.ACTIVE }),
    },
    { node: "two", row: create(ShareSchema, { state: ShareState.PENDING }) },
  ];
  const events = [
    {
      node: "one",
      row: create(AuditEventSchema, {
        share: Uint8Array.of(2),
        session: "s",
        kind: AuditKind.SHARE_REVOKED,
        atMs: BigInt(now),
      }),
    },
    {
      node: "two",
      row: create(AuditEventSchema, {
        session: "s",
        kind: AuditKind.GUEST_SENT,
        atMs: BigInt(now),
      }),
    },
  ];
  const incoming = create(SharedSchema, {
    id: Uint8Array.of(3),
    reach: { network },
    grant: { session: "s" },
  });
  const incomingRow: SharedRow = {
    id: shareHex(incoming.id),
    shared: incoming,
    nodes: ["one", "two"],
    state: "unknown",
  };
  expect(sharingStats(shares, [incomingRow], events, now)).toMatchObject({
    peopleByMe: 1,
    peopleWithMe: 1,
    conversationsByMe: 1,
    activeNow: 1,
    pendingLinks: 1,
    expiringSoon: 1,
  });
  expect(sharingStats(shares, [{ ...incomingRow, state: "ended" }], events, now)).toMatchObject({
    peopleWithMe: 0,
    conversationsWithMe: 0,
  });
  incoming.grant!.expiresMs = BigInt(now - 1);
  expect(sharingStats(shares, [incomingRow], events, now).peopleWithMe).toBe(0);
  expect(sharingStats(shares, [], events, now).days.at(-1)?.turns).toBe(1);
  expect(filterAudit(events, shares, { person: shareHex(network) })).toEqual([events[0]]);
  expect(
    filterAudit(events, shares, { node: "two", session: "s", kind: AuditKind.GUEST_SENT }),
  ).toEqual([events[1]]);
});

test("picked selections are bounded and range selections retain only their endpoints", () => {
  const picked = Array.from({ length: 512 }, (_, i) => String(i));
  expect(toggleShareSelection(picked, "extra", "pick")).toBe(picked);
  expect(toggleShareSelection(picked, "1", "pick")).toHaveLength(511);
  expect(toggleShareSelection(["first", "second"], "last", "range")).toEqual(["first", "last"]);
});

test("oversized links remain copyable without crashing the QR view", () => {
  expect(shareQrAvailable("https://client.example/#/share/abc")).toBe(true);
  expect(shareQrAvailable("a".repeat(5000))).toBe(false);
});

test("anonymous people and audit filters stay per share even when their Noise keys match", () => {
  const key = new Uint8Array(32).fill(3);
  const shares = [1, 2].map((id) => ({
    node: "one",
    row: create(ShareSchema, {
      id: Uint8Array.of(id),
      grantee: key,
      anonymous: true,
      state: ShareState.ACTIVE,
    }),
  }));
  const events = shares.map(({ row, node }) => ({
    node,
    row: create(AuditEventSchema, {
      share: row.id,
      guest: { anonymous: true, share: row.id, device: key },
    }),
  }));
  const first = sharePersonKey("one", shares[0]!.row);
  expect(first).not.toBe(sharePersonKey("one", shares[1]!.row));
  expect(guestPersonKey("one", events[0]!.row.guest!)).toBe(first);
  expect(filterAudit(events, shares, { person: first })).toEqual([events[0]]);
  expect(sharingStats(shares, [], [], Date.now()).peopleByMe).toBe(2);
});

test("every kind of event has a label of its own, and one from a newer Node a general one", () => {
  const kinds = Object.values(AuditKind).filter((v) => typeof v === "number");
  const labels = kinds.map(auditLabel);
  expect(new Set(labels).size).toBe(kinds.length);
  expect(auditLabel(9999 as AuditKind)).toBe(auditLabel(AuditKind.UNSPECIFIED));
});
