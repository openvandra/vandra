import type { Guest, Turn } from "@vandra/app";

export function turnDuration(ms: number): string {
  const sec = Math.max(1, Math.round(ms / 1000));
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m ${sec % 60}s`;
  return `${Math.floor(min / 60)}h ${min % 60}m`;
}

export type TurnTiming = { startedAt: number; endedAt?: number };

export function turnRecordsForItems(
  records: readonly Turn[],
  offsets: ReadonlyMap<string, bigint>,
  epoch: Uint8Array,
): ReadonlyMap<string, Turn> {
  const here = records
    .filter(
      (record) =>
        !record.rewound &&
        !record.dismissed &&
        record.epoch.length === epoch.length &&
        record.epoch.every((byte, index) => byte === epoch[index]),
    )
    .sort((a, b) => (a.start < b.start ? -1 : a.start > b.start ? 1 : 0));
  const maxEnd: (bigint | undefined)[] = [];
  for (let index = 0; index < here.length; index++) {
    const end = here[index]!.end;
    const previous = index ? maxEnd[index - 1] : 0n;
    maxEnd.push(
      end === undefined || previous === undefined ? undefined : end > previous ? end : previous,
    );
  }
  const result = new Map<string, Turn>();
  for (const [id, offset] of offsets) {
    let low = 0;
    let high = here.length;
    while (low < high) {
      const middle = (low + high) >>> 1;
      if (here[middle]!.start <= offset) low = middle + 1;
      else high = middle;
    }
    let selected: Turn | undefined;
    for (let index = low - 1; index >= 0; index--) {
      if (maxEnd[index] !== undefined && maxEnd[index]! <= offset) break;
      const record = here[index]!;
      if (selected && record.start < selected.start) break;
      if (record.end !== undefined && offset >= record.end) continue;
      selected = record;
    }
    if (selected) result.set(id, selected);
  }
  return result;
}

export function turnTimings(
  records: readonly Turn[],
  offsets: ReadonlyMap<string, bigint>,
  epoch: Uint8Array,
): ReadonlyMap<string, TurnTiming> {
  const result = new Map<string, TurnTiming>();
  for (const [id, record] of turnRecordsForItems(records, offsets, epoch))
    if (record.startedMs)
      result.set(id, {
        startedAt: Number(record.startedMs),
        endedAt: record.endedMs ? Number(record.endedMs) : undefined,
      });
  return result;
}
export function turnGuests(
  records: readonly Turn[],
  offsets: ReadonlyMap<string, bigint>,
  epoch: Uint8Array,
): ReadonlyMap<string, Guest> {
  const result = new Map<string, Guest>();
  if (!records.some((record) => record.guest)) return result;
  for (const [id, record] of turnRecordsForItems(records, offsets, epoch))
    if (record.guest) result.set(id, record.guest);
  return result;
}
