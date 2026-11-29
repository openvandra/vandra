import type { Pairing } from "@vandra/app";

import { t } from "../shared/messages.ts";

export function pairingTitle(pairing: Pairing): string {
  return pairing.name
    ? t(pairing.node ? "pairing.nodeNamed" : "pairing.deviceNamed", { name: pairing.name })
    : t(pairing.node ? "pairing.node" : "pairing.device");
}

// nextPairing leaves expired requests out even before the Node removes them.
export function nextPairing(pairings: Pairing[], now: number): Pairing | undefined {
  return pairings
    .filter((p) => p.expiresMs > BigInt(now))
    .sort((a, b) =>
      a.startedMs < b.startedMs ? -1 : a.startedMs > b.startedMs ? 1 : a.id.localeCompare(b.id),
    )[0];
}
