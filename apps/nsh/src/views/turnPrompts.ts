import { type Item, type Session, SessionState, type Turn } from "@vandra/app";

export type PromptPlacement = { turn: Turn; before: number };
const sameEpoch = (a: Uint8Array, b: Uint8Array) =>
  a.length === b.length && a.every((value, i) => value === b[i]);

// An abandoned turn without an end still stops at the next start.
export function promptEnd(turn: Turn, records: readonly Turn[]) {
  let end = turn.end;
  if (end === undefined)
    for (const next of records) {
      if (
        next.id > turn.id &&
        next.startedMs !== 0n &&
        sameEpoch(next.epoch, turn.epoch) &&
        next.start >= turn.start &&
        (end === undefined || next.start < end)
      )
        end = next.start;
    }
  return end;
}

// Match the web's turnPrompts rules using durable offsets, without creating Items.
export function promptPlacements(
  session: Session,
  records: readonly Turn[],
  items: readonly Item[],
  offsets: ReadonlyMap<string, bigint>,
  base: bigint,
  epoch: Uint8Array,
  matches?: Map<string, Turn>,
): PromptPlacement[] {
  const retained = records.filter((turn) => !turn.rewound && !turn.external);
  const latest = retained
    .map((turn) => turn.id)
    .sort()
    .at(-1);
  const result: PromptPlacement[] = [];
  for (const turn of retained) {
    if (!turn.prompt && !turn.attachments.length) continue;
    const number = BigInt(`0x${turn.id}`);
    const running =
      !turn.outcome &&
      (session.turns < number
        ? turn.id === latest
        : session.state !== SessionState.IDLE && session.turns === number);
    if (!turn.outcome && !running) continue;
    const begun = turn.startedMs !== 0n;
    if (begun && (!sameEpoch(turn.epoch, epoch) || turn.start < base)) continue;
    if (
      !begun &&
      !running &&
      (!sameEpoch(turn.epoch, epoch) || turn.end === undefined || turn.end < base)
    )
      continue;
    const end = promptEnd(turn, records);
    const recorded = items.find((item) => {
      if (item.kind.case !== "user" || item.kind.value.attachedTo || item.kind.value.steer)
        return false;
      const at = offsets.get(item.id);
      if (at === undefined) return running;
      return begun && at >= turn.start && (end === undefined || at < end);
    });
    if (recorded) {
      matches?.set(recorded.id, turn);
      continue;
    }
    const at = begun ? turn.start : turn.outcome ? turn.end : undefined;
    const index =
      at === undefined
        ? -1
        : items.findIndex((item) => {
            const offset = offsets.get(item.id);
            return offset === undefined || offset >= at;
          });
    result.push({ turn, before: index < 0 ? items.length : index });
  }
  return result.sort((a, b) => a.before - b.before || a.turn.id.localeCompare(b.turn.id));
}
