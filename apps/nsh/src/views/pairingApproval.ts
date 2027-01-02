import type { NodeRow, Pairing } from "@vandra/app";
import { sharedText } from "./messages.ts";

const MAX_TIMEOUT_MS = 2_147_483_647;

/** Oldest unexpired pairing across all Nodes in the Network. */
export function nextLivePairing(
  pairings: readonly NodeRow<Pairing>[],
  now: number,
): NodeRow<Pairing> | undefined {
  return pairings
    .filter(({ row }) => row.expiresMs > BigInt(now))
    .toSorted((a, b) =>
      a.row.startedMs < b.row.startedMs
        ? -1
        : a.row.startedMs > b.row.startedMs
          ? 1
          : a.id.localeCompare(b.id),
    )[0];
}

/** Localized heading for a pairing request, naming the target machine when there are several. */
export function pairingHeading(pairing: Pairing, nodeName?: string): string {
  const key = pairing.node
    ? pairing.name
      ? "pairing.nodeNamed"
      : "pairing.node"
    : pairing.name
      ? "pairing.deviceNamed"
      : "pairing.device";
  const base = sharedText(key).replace("{name}", pairing.name);
  return nodeName ? `${base} · ${nodeName}` : base;
}

/** Milliseconds until a pairing expires, clamped for setTimeout; undefined if already expired. */
export function expiryDelayMs(expiresMs: bigint, now: number): number | undefined {
  const remaining = expiresMs - BigInt(now);
  if (remaining <= 0n) return undefined;
  return remaining > BigInt(MAX_TIMEOUT_MS) ? MAX_TIMEOUT_MS : Number(remaining);
}
