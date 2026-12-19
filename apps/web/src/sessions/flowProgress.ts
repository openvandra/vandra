import { type Item, type SessionQueue, type Turn, TurnStatus } from "@vandra/app";
import type { MessageKey } from "../shared/messages.ts";

// Only show a reply from a complete, matching transcript range. The next
// agent message in a partial log could belong to an unrelated turn.
function reply(turn: Turn, items: Item[], base: bigint, epoch: Uint8Array) {
  if (
    !turn.outcome ||
    turn.end === undefined ||
    turn.start >= turn.end ||
    turn.end > base + BigInt(items.length) ||
    !epoch.length ||
    epoch.length !== turn.epoch.length ||
    !epoch.every((v, i) => v === turn.epoch[i])
  )
    return;
  if (turn.start < base) return { earlier: true };
  for (let i = Number(turn.end - base) - 1; i >= Number(turn.start - base); i--) {
    const kind = items[i]!.kind;
    if (kind.case === "agent" && kind.value.text) return { text: kind.value.text };
  }
}

function status(turn: Turn): MessageKey {
  if (!turn.outcome) return "command.running";
  switch (turn.outcome.status) {
    case TurnStatus.COMPLETED:
      return "plan.doneStep";
    case TurnStatus.FAILED:
      return "command.failed";
    case TurnStatus.INTERRUPTED:
      return "watch.result.interrupted";
    case TurnStatus.CANCELLED:
      return "turn.cancelled";
    default:
      return "flow.unavailable";
  }
}

export interface StepDecision {
  prompt: string;
  text: string;
}

export function decisionError(
  prompt: string,
  draft: StepDecision | undefined,
): MessageKey | undefined {
  if (!draft) return;
  if (draft.prompt !== prompt) return "flow.changed";
  if (!draft.text.trim() || draft.text.includes("\0")) return "flow.invalidDecision";
  // The Node joins the prompt and answer with a blank line.
  if (new TextEncoder().encode(`${prompt}\n\n${draft.text}`).length > 65536)
    return "flow.decisionTooLong";
}

export function flowCheckpoint(queue: SessionQueue) {
  const next = queue.flow.find((step) => !step.turn && !step.removed);
  if (next?.pauseBefore && queue.entries.some((m) => m.id === next.entry)) return next.entry;
}

export function flowProgress(
  queue: SessionQueue,
  records: Turn[],
  items: Item[],
  base: bigint,
  epoch: Uint8Array,
  waitingTurn = "",
) {
  return queue.flow.map((step) => {
    const turn = step.turn ? records.find((r) => r.id === step.turn && !r.rewound) : undefined;
    const answer = turn && reply(turn, items, base, epoch);
    const waiting = !!turn && !turn.outcome && turn.id === waitingTurn;
    const queued = queue.entries.find((m) => m.id === step.entry);
    const starting = queue.starting?.id === step.entry ? queue.starting : undefined;
    const label: MessageKey = step.removed
      ? "queue.announceRemovedOne"
      : turn
        ? status(turn)
        : starting
          ? "flow.starting"
          : queued
            ? step.pauseBefore
              ? "flow.confirmation"
              : "queue.justQueued"
            : "flow.unavailable";
    return {
      entry: step.entry,
      label: waiting ? ("work.waiting" as const) : label,
      waiting,
      prompt: turn?.prompt ?? starting?.text ?? queued?.text,
      error: turn?.outcome?.error,
      earlier: answer?.earlier === true,
      result: answer?.text,
    };
  });
}
