import type { NodeEntry } from "./nodes.ts";

// outOfReach says every Node of the Network has been tried and none
// reached: no longer one machine offline but the Network itself, as
// when the address this browser paired at now leads elsewhere.
export const outOfReach = (entries: Pick<NodeEntry, "state" | "retries">[]) =>
  entries.length > 0 && entries.every((e) => e.state !== "connected" && e.retries > 0);
