import {
  type AuditEvent,
  AuditKind,
  type CreateInvite,
  type Guest,
  type Item,
  type Share,
  ShareLevel,
  ShareState,
} from "@vandra/app";
import { t } from "../shared/messages.ts";
import type { SharedRow } from "./sharedRows.ts";

// A newer Node can report a kind this page does not know.
export const auditLabel = (kind: AuditKind) =>
  t(`sharing.event${kind in AuditKind ? kind : AuditKind.UNSPECIFIED}`);

export const shareHex = (bytes: Uint8Array) =>
  Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
// Anonymous identities are shown separately for each share, never as Networks.
export const sharePersonKey = (node: string, share: Share) =>
  share.anonymous ? `share:${node}:${shareHex(share.id)}` : shareHex(share.grantee);
export const guestPersonKey = (node: string, guest: Guest) =>
  guest.anonymous ? `share:${node}:${shareHex(guest.share)}` : shareHex(guest.network);
export const shareDay = 86_400_000;
export type SelectionScope =
  | { kind: "whole" }
  | { kind: "from"; id: string }
  | { kind: "range" | "pick"; ids: string[] };
const selectionItems = (items: Item[]) =>
  items.filter((i) => i.kind.case === "user" || i.kind.case === "agent");
export class ShareSelectionError extends Error {}
export function inviteScope(scope: SelectionScope, items: Item[]): CreateInvite["scope"] {
  if (scope.kind === "whole") return { case: "whole", value: { $typeName: "vandra.app.v1.Whole" } };
  if (scope.kind === "from") {
    if (!items.some((i) => i.id === scope.id && i.kind.case === "user"))
      throw new ShareSelectionError("invalid selection");
    return { case: "from", value: scope.id };
  }
  const available = selectionItems(items);
  const chosen = new Set(scope.ids);
  const ordered = available.filter((i) => chosen.has(i.id)).map((i) => i.id);
  if (
    !ordered.length ||
    ordered.length !== chosen.size ||
    (scope.kind === "pick" && ordered.length > 512)
  )
    throw new ShareSelectionError("invalid selection");
  return scope.kind === "range"
    ? {
        case: "range",
        value: { $typeName: "vandra.app.v1.ItemRange", first: ordered[0]!, last: ordered.at(-1)! },
      }
    : { case: "pick", value: { $typeName: "vandra.app.v1.ItemIds", ids: ordered } };
}
export function shareValidation(
  level: ShareLevel,
  expiresMs: bigint,
  scope: SelectionScope,
  now: number,
): "share.invalidLevel" | "share.invalidExpiry" | "share.wholeRequired" | undefined {
  if (level < ShareLevel.VIEW || level > ShareLevel.MANAGE) return "share.invalidLevel";
  if (scope.kind !== "whole" && level !== ShareLevel.VIEW) return "share.wholeRequired";
  if (
    (expiresMs !== 0n && expiresMs <= BigInt(now)) ||
    (level >= ShareLevel.APPROVE && (expiresMs === 0n || expiresMs > BigInt(now + 7 * shareDay)))
  )
    return "share.invalidExpiry";
}
export function selectedIds(items: Item[], ids: string[], mode: "range" | "pick") {
  const ordered = selectionItems(items).map((i) => i.id);
  const chosen = ordered.filter((id) => ids.includes(id));
  if (mode === "pick" || !chosen.length) return chosen;
  return ordered.slice(ordered.indexOf(chosen[0]!), ordered.indexOf(chosen.at(-1)!) + 1);
}
export function toggleShareSelection(ids: string[], id: string, mode: "range" | "pick"): string[] {
  if (ids.includes(id)) return ids.filter((value) => value !== id);
  if (mode === "pick") return ids.length < 512 ? [...ids, id] : ids;
  return ids.length < 2 ? [...ids, id] : [ids[0]!, id];
}
export type Located<T> = { node: string; row: T };
export type AuditFilter = {
  person?: string | undefined;
  session?: string | undefined;
  node?: string | undefined;
  kind?: AuditKind | undefined;
};
export function filterAudit(
  events: Located<AuditEvent>[],
  shares: Located<Share>[],
  filter: AuditFilter,
) {
  const people = new Map(
    shares.map((s) => [`${s.node}:${shareHex(s.row.id)}`, sharePersonKey(s.node, s.row)]),
  );
  return events
    .filter(
      ({ node, row }) =>
        (!filter.person ||
          (row.guest
            ? guestPersonKey(node, row.guest)
            : people.get(`${node}:${shareHex(row.share)}`)) === filter.person) &&
        (!filter.session || row.session === filter.session) &&
        (!filter.node || node === filter.node) &&
        (filter.kind === undefined || row.kind === filter.kind),
    )
    .sort((a, b) => Number(b.row.atMs - a.row.atMs));
}
export const liveShares = (shares: Located<Share>[]) =>
  shares.filter((s) => s.row.state === ShareState.ACTIVE);
export function sharingStats(
  shares: Located<Share>[],
  incoming: SharedRow[],
  audit: Located<AuditEvent>[],
  now: number,
) {
  const active = liveShares(shares);
  const shared = incoming
    .filter((s) => s.state !== "ended")
    .map((s) => s.shared)
    .filter((s) => s.grant && (!s.grant.expiresMs || s.grant.expiresMs > BigInt(now)));
  const today = new Date(now).setHours(0, 0, 0, 0);
  const days = Array.from({ length: 30 }, (_, i) => {
    const d = new Date(today);
    d.setDate(d.getDate() - 29 + i);
    return { day: d.getTime(), turns: 0, views: 0 };
  });
  for (const { row } of audit) {
    const day = new Date(Number(row.atMs)).setHours(0, 0, 0, 0);
    const bucket = days.find((d) => d.day === day);
    if (bucket && row.kind === AuditKind.GUEST_SENT) bucket.turns++;
    if (bucket && row.kind === AuditKind.GUEST_VIEWED) bucket.views++;
  }
  return {
    peopleByMe: new Set(active.map((s) => sharePersonKey(s.node, s.row))).size,
    peopleWithMe: new Set(shared.flatMap((s) => (s.reach ? [shareHex(s.reach.network)] : []))).size,
    conversationsByMe: new Set(active.map((s) => `${s.node}:${s.row.session}`)).size,
    conversationsWithMe: new Set(
      shared.map((s) => `${shareHex(s.reach?.network ?? new Uint8Array())}:${s.grant?.session}`),
    ).size,
    activeNow: new Set(
      active.filter((s) => s.row.guests > 0).map((s) => sharePersonKey(s.node, s.row)),
    ).size,
    pendingLinks: shares.filter((s) => s.row.state === ShareState.PENDING).length,
    expiringSoon: active.filter(
      (s) => s.row.expiresMs > BigInt(now) && s.row.expiresMs <= BigInt(now + 7 * shareDay),
    ).length,
    days,
  };
}
