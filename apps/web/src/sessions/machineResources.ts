import type { MachineResources } from "@vandra/app";

// Use the lowest available fraction for pressure and the smallest
// headroom in bytes for capacity. These can come from different limits.
export function memoryStatus(r: MachineResources) {
  if (r.rapidSwapGrowthBytes !== undefined)
    return { level: "resources.rapidSwap", bytes: r.rapidSwapGrowthBytes } as const;
  let available = r.cgroupAvailableBytes;
  let fraction = r.cgroupAvailableFraction;
  if (r.totalBytes && r.availableBytes !== undefined) {
    fraction = Math.min(fraction ?? 1, Number(r.availableBytes) / Number(r.totalBytes));
    if (available === undefined || r.availableBytes < available) available = r.availableBytes;
  }
  if (available === undefined || fraction === undefined) return;
  const level =
    fraction < 0.05
      ? "resources.critical"
      : fraction < 0.15
        ? "resources.warning"
        : "resources.normal";
  return { level, bytes: available } as const;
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
