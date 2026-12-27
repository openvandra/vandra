import { ShareLevel } from "@vandra/app";
export type ShareScope =
  | { kind: "whole" }
  | { kind: "from"; id: string }
  | { kind: "range" | "pick"; ids: string[] };
export const shareDay = 86_400_000;
export function shareValidation(
  level: ShareLevel,
  expiresMs: bigint,
  scope: ShareScope,
  now: number,
) {
  if (level < ShareLevel.VIEW || level > ShareLevel.MANAGE) return "share.invalidLevel" as const;
  if (scope.kind !== "whole" && level !== ShareLevel.VIEW) return "share.wholeRequired" as const;
  if (
    (expiresMs !== 0n && expiresMs <= BigInt(now)) ||
    (level >= ShareLevel.APPROVE && (expiresMs === 0n || expiresMs > BigInt(now + 7 * shareDay)))
  )
    return "share.invalidExpiry" as const;
}

export function selectedShareIds(
  items: readonly import("@vandra/app").Item[],
  ids: readonly string[],
  mode: "range" | "pick",
): string[] {
  const ordered = items
    .filter((item) => item.kind.case === "user" || item.kind.case === "agent")
    .map((item) => item.id);
  const chosen = ordered.filter((id) => ids.includes(id));
  if (mode === "pick" || !chosen.length) return chosen;
  return ordered.slice(ordered.indexOf(chosen[0]!), ordered.indexOf(chosen.at(-1)!) + 1);
}
export function toggleShareSelection(
  ids: readonly string[],
  id: string,
  mode: "range" | "pick",
): string[] {
  if (ids.includes(id)) return ids.filter((value) => value !== id);
  if (mode === "pick") return ids.length < 512 ? [...ids, id] : [...ids];
  return ids.length < 2 ? [...ids, id] : [ids[0]!, id];
}

export function inviteScope(
  scope: ShareScope,
  items: import("@vandra/app").Item[],
): import("@vandra/app").CreateInvite["scope"] {
  if (scope.kind === "whole") return { case: "whole", value: { $typeName: "vandra.app.v1.Whole" } };
  if (scope.kind === "from") {
    if (!items.some((i) => i.id === scope.id && i.kind.case === "user"))
      throw new Error("invalid selection");
    return { case: "from", value: scope.id };
  }
  const available = items.filter((item) => item.kind.case === "user" || item.kind.case === "agent");
  const chosen = new Set(scope.ids);
  const ordered = available.filter((i) => chosen.has(i.id)).map((i) => i.id);
  if (
    !ordered.length ||
    ordered.length !== chosen.size ||
    (scope.kind === "pick" && ordered.length > 512)
  )
    throw new Error("invalid selection");
  return scope.kind === "range"
    ? {
        case: "range",
        value: { $typeName: "vandra.app.v1.ItemRange", first: ordered[0]!, last: ordered.at(-1)! },
      }
    : { case: "pick", value: { $typeName: "vandra.app.v1.ItemIds", ids: ordered } };
}
