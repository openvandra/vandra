import type { Voice, VoiceReach } from "@vandra/app";

// MachineReach is how one Node reaches the engine: by url, taking
// latencyMs; undefined url where it reaches none or has not said.
export type MachineReach = { url?: string; latencyMs?: number };

// reachOf is what reach says of held, ignoring a probe of another setting.
export function reachOf(reach: VoiceReach | undefined, held: Voice | undefined): MachineReach {
  if (!reach?.reachable || !held || reach.changedMs !== held.changedMs) return {};
  const urls = held.ws?.urls ?? held.volc?.urls ?? [];
  // An engine with no address of its own is reached at its default.
  const known = urls.length === 0 ? reach.url !== "" : urls.includes(reach.url);
  return known ? { url: reach.url, latencyMs: reach.latencyMs } : {};
}

// noneReaches tells whether every Node that said reaches no address.
export function noneReaches(reaches: (VoiceReach | undefined)[], held: Voice | undefined): boolean {
  const said = reaches.filter((r) => r && held && r.changedMs === held.changedMs);
  return said.length > 0 && said.every((r) => !r?.reachable);
}
