import type { TranscriptLoad } from "@vandra/app";

// loadPercent is how far a conversation still loading has come, 0 to 100
// to a tenth: what has arrived of the entries asked for, when known; else
// how far the Node has read the transcript while it says; else all of it
// once the Node has said it read it, and none before.
export function loadPercent(
  arrived: number | undefined,
  reading: TranscriptLoad | undefined,
  read: boolean,
): number {
  if (arrived !== undefined) return Math.round(arrived * 1000) / 10;
  if (reading && reading.total > 0n)
    return Math.min(100, Number((reading.read * 1000n) / reading.total) / 10);
  return read ? 100 : 0;
}
