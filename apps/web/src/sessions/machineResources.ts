import type { MachineResources } from "@vandra/app";

// These bands describe available memory, independently of OS pressure flags.
export function headroom(r: MachineResources) {
  if (r.availableBytes === undefined || !r.totalBytes) return;
  const percent = (100 * Number(r.availableBytes)) / Number(r.totalBytes);
  if (percent < 5) return "resources.critical";
  if (percent < 15) return "resources.warning";
  return "resources.normal";
}

// Group the last hour into six ten-minute intervals ending at the current
// sample. Leave gaps where the Node had no reading.
export function memoryLows(r: MachineResources) {
  const minute = 60_000;
  const start = Math.floor(Number(r.sampledMs) / minute) * minute - 59 * minute;
  const lows = new Map<number, bigint>();
  for (const sample of r.history) {
    const offset = Number(sample.minuteMs) - start;
    const bucket = Math.floor(offset / (10 * minute));
    if (bucket < 0 || bucket >= 6) continue;
    const time = start + bucket * 10 * minute;
    const low = lows.get(time);
    if (low === undefined || sample.availableBytes < low) lows.set(time, sample.availableBytes);
  }
  return lows;
}
