import { type Item, type Session, SessionState, type Turn, turnId } from "@vandra/app";
import { opensRow } from "../client/turns.ts";

export type PromptPlacement = { turn: Turn; before: number };
const sameEpoch = (a: Uint8Array, b: Uint8Array) =>
  a.length === b.length && a.every((value, i) => value === b[i]);

// A session's first turn begins before the transcript has an epoch; the Node
// fills turn.epoch in once the turn ends (internal/app/turnlog.go:ended).
export const turnMatchesEpoch = (
  turn: Pick<Turn, "epoch" | "start" | "outcome">,
  epoch: Uint8Array,
) =>
  sameEpoch(turn.epoch, epoch) || (turn.epoch.length === 0 && turn.start === 0n && !turn.outcome);

// An abandoned turn without an end still stops at the next start.
export function promptEnd(turn: Turn, records: readonly Turn[], epoch?: Uint8Array) {
  let end = turn.end;
  if (end === undefined)
    for (const next of records) {
      if (
        next.id > turn.id &&
        next.startedMs !== 0n &&
        (sameEpoch(next.epoch, turn.epoch) ||
          (epoch !== undefined &&
            turn.epoch.length === 0 &&
            turn.start === 0n &&
            !turn.outcome &&
            sameEpoch(next.epoch, epoch))) &&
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
  const retained = records.filter((turn) => !turn.rewound && !turn.dismissed && !turn.external);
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
    if (begun && (!turnMatchesEpoch(turn, epoch) || turn.start < base)) continue;
    if (
      !begun &&
      !running &&
      (!sameEpoch(turn.epoch, epoch) || turn.end === undefined || turn.end < base)
    )
      continue;
    const end = promptEnd(turn, records, epoch);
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

// What only a running turn adds: a notice or usage can follow its end.
const work = new Set(["agent", "reasoning", "toolCall"]);

// What was last known of a session's turns, also while another is on screen.
export type KnownTurns = {
  current: string;
  // The entries there were, and where the next would go, as the latest turn was
  // first known.
  earlier?: { ids: ReadonlySet<string>; end: bigint };
  // Each turn's first entry, until history has it.
  live: Map<string, string>;
};

export type TurnBounds = {
  // The first entries of the turns the agent began on its own.
  starts: ReadonlySet<string>;
  // What is shown last is from before the latest turn.
  before: boolean;
  // The latest turn runs and has shown nothing yet.
  waiting: boolean;
};

// A turn the agent begins on its own, as when a background task ends, has no
// message. It begins at its first entry, so the answer before it stays shown.
// The session, its records, live entries and history arrive separately. An
// entry not in history yet is placed by where history will have it, or, having
// come after the latest turn was known, in that turn. That place is kept until
// history has the entry.
export function turnBounds(scopes: Map<string, KnownTurns> = new Map()) {
  return (
    key: string,
    count: bigint,
    records: readonly Turn[],
    items: readonly Item[],
    offsets: ReadonlyMap<string, bigint>,
    base: bigint,
    epoch: Uint8Array,
  ): TurnBounds => {
    const own = new Map(
      records
        .filter(
          (turn) =>
            !turn.external &&
            !turn.rewound &&
            !turn.dismissed &&
            (turn.startedMs === 0n || sameEpoch(turn.epoch, epoch)),
        )
        .map((turn) => [turn.id, turn]),
    );
    let number = count;
    for (const id of own.keys()) {
      if (!/^[0-9a-f]+$/.test(id)) continue;
      const n = BigInt(`0x${id}`);
      if (n > number) number = n;
    }
    const latest = turnId(number);
    const seen: KnownTurns = scopes.get(key) ?? { current: latest, live: new Map() };
    scopes.delete(key);
    scopes.set(key, seen);
    if (scopes.size > 50) scopes.delete(scopes.keys().next().value ?? "");
    if (latest !== seen.current) {
      let end = base;
      for (const item of items) end = (offsets.get(item.id) ?? end) + 1n;
      // Going from no turns to some is the session being read.
      seen.earlier =
        seen.current === turnId(0n)
          ? undefined
          : { ids: new Set(items.map((item) => item.id)), end };
      seen.current = latest;
    }
    const { earlier, live } = seen;
    const record = own.get(latest);
    const begun = record && record.startedMs !== 0n ? record : undefined;
    // Until its record says where it began, that is where the one before ended.
    const start = begun?.start ?? own.get(turnId(number - 1n))?.end;
    const bounds: { id: string; start: bigint | undefined }[] = [...own.values()].filter(
      (turn) => turn.woken && turn.startedMs !== 0n && turn.start >= base,
    );
    if (!begun && number > 0n) bounds.push({ id: latest, start });
    // Work after the latest turn's end is the next one's, not counted yet.
    const next = turnId(number + 1n);
    if (record?.outcome && record.end !== undefined) bounds.push({ id: next, start: record.end });
    bounds.sort((a, b) => a.id.length - b.id.length || (a.id < b.id ? -1 : 1));
    const known = new Set(bounds.map((bound) => bound.id));
    for (const id of live.keys()) if (!known.has(id)) live.delete(id);

    const came = (item: Item) => {
      if (!earlier || earlier.ids.has(item.id)) return false;
      const recorded = offsets.get(item.id);
      return recorded === undefined || (start === undefined && recorded >= earlier.end);
    };
    const starts = new Set<string>();
    const users = new Set<string>();
    let index = 0;
    // History has no gaps, so this is the offset an entry not in it yet will have.
    let end = base;
    let owned = false;
    for (const item of items) {
      const recorded = offsets.get(item.id);
      const at = recorded ?? end;
      end = at + 1n;
      const opens = opensRow(item, users);
      if (item.kind.case === "user") users.add(item.id);
      if (!opens) continue;
      const adds = item.kind.case === "user" || work.has(item.kind.case ?? "");
      if ((begun || adds) && (came(item) || (start !== undefined && at >= start))) owned = true;
      let found = false;
      while (index < bounds.length) {
        const bound = bounds[index]!;
        const reached = bound.start !== undefined && bound.start <= at;
        const placed =
          (recorded === undefined && live.get(bound.id) === item.id) ||
          (bound.id === latest && came(item));
        if (!reached && !placed) break;
        if (!adds && (bound.id === next || (bound.id === latest && !begun))) break;
        if (bound.id === latest) owned = true;
        if (recorded === undefined) live.set(bound.id, item.id);
        else live.delete(bound.id);
        index++;
        found = true;
      }
      if (found && item.kind.case !== "user" && item.kind.case !== "compaction")
        starts.add(item.id);
    }
    const before = (start !== undefined || !!earlier) && !owned;
    return { starts, before, waiting: before && !record?.outcome };
  };
}
