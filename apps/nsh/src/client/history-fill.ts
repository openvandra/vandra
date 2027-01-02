import type { Item, Turn } from "@vandra/app";

function sameEpoch(a: Uint8Array | undefined, b: Uint8Array | undefined): boolean {
  return Boolean(
    a && b && a.length > 0 && a.length === b.length && a.every((byte, index) => byte === b[index]),
  );
}

/**
 * Reports whether an item at `offset` begins a turn: a user prompt (excluding
 * steers attached to an existing turn), a compaction divider, or the recorded
 * start of any non-rewound turn in the same epoch (including agent-initiated
 * woken turns that have no user message).
 */
export function itemStartsTurn(
  item: Item,
  offset: bigint | undefined,
  turnRecords?: readonly Turn[],
  epoch?: Uint8Array,
): boolean {
  if (item.kind.case === "compaction") return true;
  if (item.kind.case === "user" && !item.kind.value.attachedTo) return true;
  if (offset === undefined || !turnRecords?.length || !epoch?.length) return false;
  return turnRecords.some(
    (turn) =>
      !turn.rewound &&
      !turn.dismissed &&
      sameEpoch(turn.epoch, epoch) &&
      turn.start === offset &&
      (turn.end === undefined || offset < turn.end),
  );
}

/**
 * Reports whether the earliest durable item in the loaded window starts a turn.
 */
export function startsAtTurnBoundary(
  items: readonly Item[],
  itemOffsets?: ReadonlyMap<string, bigint>,
  transcriptBase?: bigint,
  turnRecords?: readonly Turn[],
  transcriptEpoch?: Uint8Array,
): boolean {
  const first = itemOffsets ? items.find((item) => itemOffsets.has(item.id)) : items[0];
  if (!first) return false;
  const offset = itemOffsets ? itemOffsets.get(first.id) : transcriptBase;
  return itemStartsTurn(first, offset, turnRecords, transcriptEpoch);
}

export function decideHistoryFill(input: {
  catchingUp: boolean;
  connected: boolean;
  moreHistory: boolean;
  loadingHistory: boolean;
  historyLimited: boolean;
  turnsReady: boolean;
  inFlight: boolean;
  autoStopped: boolean;
  atTurnBoundary: boolean;
  underfilled: boolean;
}): boolean {
  if (
    input.catchingUp ||
    !input.connected ||
    !input.moreHistory ||
    input.historyLimited ||
    input.loadingHistory ||
    !input.turnsReady ||
    input.inFlight ||
    input.autoStopped
  ) {
    return false;
  }
  return !input.atTurnBoundary || input.underfilled;
}
