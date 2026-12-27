import {
  type AuditEvent,
  AuditKind,
  type Guest,
  type Share,
  type Shared,
  ShareState,
} from "@vandra/app";
export type Located<T> = { node: string; row: T };
export type SharedRow = {
  id: string;
  shared: Shared;
  nodes: string[];
  state: "reachable" | "offline" | "unknown" | "ended";
};
export const shareHex = (bytes: Uint8Array) =>
  Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
const person = (node: string, row: Share) =>
  row.anonymous ? `share:${node}:${shareHex(row.id)}` : shareHex(row.grantee);
export function sharingStats(shares: Located<Share>[], incoming: SharedRow[], now: number) {
  const active = shares.filter((s) => s.row.state === ShareState.ACTIVE);
  const received = incoming
    .filter((s) => s.state !== "ended")
    .map((s) => s.shared)
    .filter((s) => s.grant && (!s.grant.expiresMs || s.grant.expiresMs > BigInt(now)));
  return {
    peopleByMe: new Set(active.map((s) => person(s.node, s.row))).size,
    peopleWithMe: new Set(received.flatMap((s) => (s.reach ? [shareHex(s.reach.network)] : [])))
      .size,
    conversationsByMe: new Set(active.map((s) => `${s.node}:${s.row.session}`)).size,
    conversationsWithMe: new Set(
      received.map((s) => `${shareHex(s.reach?.network ?? new Uint8Array())}:${s.grant?.session}`),
    ).size,
    activeNow: new Set(active.filter((s) => s.row.guests > 0).map((s) => person(s.node, s.row)))
      .size,
    pendingLinks: shares.filter((s) => s.row.state === ShareState.PENDING).length,
    expiringSoon: active.filter(
      (s) => s.row.expiresMs > BigInt(now) && s.row.expiresMs <= BigInt(now + 7 * 86400000),
    ).length,
  };
}
export function latestAudit(events: Located<AuditEvent>[]) {
  return events.toSorted((a, b) => Number(b.row.atMs - a.row.atMs));
}

export const guestPersonKey = (node: string, guest: Guest) =>
  guest.anonymous ? `share:${node}:${shareHex(guest.share)}` : shareHex(guest.network);
export const sharePersonKey = (node: string, share: Share) => person(node, share);
export type AuditFilter = { person?: string; node?: string; session?: string; kind?: number };
export function filterAudit(
  events: Located<AuditEvent>[],
  shares: Located<Share>[],
  filter: AuditFilter,
) {
  const people = new Map(
    shares.map(({ node, row }) => [`${node}:${shareHex(row.id)}`, person(node, row)]),
  );
  return latestAudit(
    events.filter(
      ({ node, row }) =>
        (!filter.person ||
          (row.guest
            ? guestPersonKey(node, row.guest)
            : people.get(`${node}:${shareHex(row.share)}`)) === filter.person) &&
        (!filter.node || node === filter.node) &&
        (!filter.session || row.session === filter.session) &&
        (filter.kind === undefined || row.kind === filter.kind),
    ),
  );
}

export function guestActivity(
  shares: Located<Share>[],
  events: Located<AuditEvent>[],
  now: number,
) {
  const today = new Date(now).setHours(0, 0, 0, 0);
  const days = Array.from({ length: 30 }, (_, i) => {
    const date = new Date(today);
    date.setDate(date.getDate() - 29 + i);
    return { day: date.getTime(), turns: 0, views: 0 };
  });
  const people = new Map<
    string,
    {
      id: string;
      name: string;
      anonymous: boolean;
      online: boolean;
      turns: number;
      views: number;
      last: number;
    }
  >();
  for (const { node, row } of shares) {
    if (row.state !== ShareState.ACTIVE) continue;
    const id = person(node, row);
    const entry = people.get(id) ?? {
      id,
      name: row.granteeName || "",
      anonymous: row.anonymous,
      online: false,
      turns: 0,
      views: 0,
      last: 0,
    };
    entry.online ||= row.guests > 0;
    entry.last = Math.max(entry.last, Number(row.lastSeenMs));
    people.set(id, entry);
  }
  for (const { node, row } of events) {
    const day = new Date(Number(row.atMs)).setHours(0, 0, 0, 0);
    const bucket = days.find((d) => d.day === day);
    if (bucket && row.kind === AuditKind.GUEST_SENT) bucket.turns++;
    if (bucket && row.kind === AuditKind.GUEST_VIEWED) bucket.views++;
    if (!row.guest || Number(row.atMs) < days[0]!.day) continue;
    const entry = people.get(guestPersonKey(node, row.guest));
    if (!entry) continue;
    if (row.kind === AuditKind.GUEST_SENT) entry.turns++;
    if (row.kind === AuditKind.GUEST_VIEWED) entry.views++;
  }
  return { days, people: [...people.values()].sort((a, b) => b.turns - a.turns) };
}
