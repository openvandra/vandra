import { SessionState, type Turn, TurnStatus } from "@vandra/app";
import type { Snapshot } from "./client.ts";

export type RewindEditPoint = {
  kind: "rewind";
  item: string;
  at: string;
  turn: string;
  text: string;
  epoch: Uint8Array;
};

export type DismissEditPoint = {
  kind: "dismiss";
  turn: string;
  text: string;
  epoch: Uint8Array;
};

export type EditPoint = RewindEditPoint | DismissEditPoint;

export type FailedDeleteTarget =
  | { kind: "dismiss"; turn: string; expectedLastTurn?: string; epoch: Uint8Array }
  | {
      kind: "rewind";
      item: string;
      at: string;
      turn: string;
      expectedLastTurn: string;
      epoch: Uint8Array;
    };

export type FailedMessageAction = {
  retry?: { target: FailedDeleteTarget; text: string };
  edit?: EditPoint;
  remove?: FailedDeleteTarget;
};

export const promptRowId = (turnId: string) => `prompt:${turnId}`;

const sameEpoch = (a: Uint8Array, b: Uint8Array) =>
  a.length === b.length && a.every((byte, i) => byte === b[i]);

export function editablePoints(state: Snapshot): ReadonlyMap<string, RewindEditPoint> {
  const result = new Map<string, RewindEditPoint>();
  const session = state.sessions.find((s) => s.id === state.selected);
  if (
    !state.connected ||
    state.catchingUp ||
    state.queued !== 0 ||
    !session ||
    session.state !== SessionState.IDLE ||
    session.elsewhere ||
    session.removed ||
    session.background.length ||
    !state.agents.find((a) => a.id === session.agent)?.fork ||
    state.unsent.some((sent) => sent.session === session.id)
  )
    return result;
  const records = state.turnRecords.filter(
    (r) => !r.rewound && !r.dismissed && !r.woken && sameEpoch(r.epoch, state.transcriptEpoch),
  );
  const completeStart = [...state.itemOffsets.values()].some((offset) => offset === 0n);
  let previousUser = false;
  let lastAgent: string | undefined;
  for (const item of state.items) {
    const offset = state.itemOffsets.get(item.id);
    if (item.kind.case === "agent" && offset !== undefined) lastAgent = item.id;
    if (item.kind.case === "compaction") lastAgent = undefined;
    if (item.kind.case !== "user") continue;
    const at = lastAgent ?? (!previousUser && completeStart ? "" : undefined);
    const matches = records.filter((r) => r.start === offset);
    const record = matches.find((r) => !r.external) ?? matches[0];
    if (offset !== undefined && at !== undefined && record && !record.attachments.length)
      result.set(item.id, {
        kind: "rewind",
        item: item.id,
        at,
        turn: record.id,
        text: item.kind.value.text,
        epoch: record.epoch,
      });
    previousUser = true;
    lastAgent = undefined;
  }
  return result;
}

/**
 * Computes Retry, Edit, and Delete actions for failed turns in the selected
 * session:
 * - Unrecorded failed turns can always be deleted via `session.dismissTurn` on
 *   any agent; the latest unrecorded failed turn (with no later external work)
 *   can also be retried or edited in place.
 * - Recorded failed turns can be deleted or retried via guarded `session.rewind`
 *   only when they are the latest active turn, the agent supports `fork`, no
 *   external items follow, and the item immediately preceding the turn is a
 *   recorded agent item (or start of transcript).
 */
export function failedMessageActions(state: Snapshot): ReadonlyMap<string, FailedMessageAction> {
  const result = new Map<string, FailedMessageAction>();
  const session = state.sessions.find((s) => s.id === state.selected);
  if (
    !state.connected ||
    !state.turnsReady ||
    state.sessionInvalidated ||
    state.catchingUp ||
    !session ||
    session.state !== SessionState.IDLE ||
    session.elsewhere ||
    session.removed ||
    state.unsent.some((sent) => sent.session === session.id)
  )
    return result;

  const active = state.turnRecords.filter((r) => !r.rewound && !r.dismissed);
  let latestNode: Turn | undefined;
  for (const r of active) {
    if (r.external) continue;
    if (!latestNode || r.id > latestNode.id) latestNode = r;
  }

  let transcriptHead = 0n;
  let completeStart = false;
  const itemByOffset = new Map<bigint, (typeof state.items)[number]>();
  for (const item of state.items) {
    const offset = state.itemOffsets.get(item.id);
    if (offset === undefined) continue;
    itemByOffset.set(offset, item);
    if (offset === 0n) completeStart = true;
    if (offset + 1n > transcriptHead) transcriptHead = offset + 1n;
  }

  const hasLaterExternal = (turn: Turn) => {
    if (turn.end === undefined) return true;
    if (!sameEpoch(turn.epoch, state.transcriptEpoch)) return true;
    if (transcriptHead > turn.end) return true;
    return active.some(
      (ext) => ext.external && (!sameEpoch(ext.epoch, turn.epoch) || ext.start >= turn.end!),
    );
  };

  const canSendNow = state.queued === 0 && session.background.length === 0;

  // 1. Unrecorded failed turns (work across all agents, regardless of fork).
  for (const r of active) {
    if (r.external || !r.unrecorded || r.outcome?.status !== TurnStatus.FAILED) continue;
    const key = promptRowId(r.id);
    const remove: FailedDeleteTarget = { kind: "dismiss", turn: r.id, epoch: r.epoch };
    const action: FailedMessageAction = { remove };
    if (
      canSendNow &&
      !r.woken &&
      r.id === latestNode?.id &&
      !r.attachments.length &&
      r.prompt.trim().length > 0 &&
      !hasLaterExternal(r)
    ) {
      action.edit = { kind: "dismiss", turn: r.id, text: r.prompt, epoch: r.epoch };
      action.retry = {
        target: { kind: "dismiss", turn: r.id, expectedLastTurn: r.id, epoch: r.epoch },
        text: r.prompt,
      };
    }
    result.set(key, action);
  }

  // 2. Latest recorded failed turn (requires agent.fork + safe adjacent cut).
  const agent = state.agents.find((a) => a.id === session.agent);
  if (
    canSendNow &&
    agent?.fork &&
    latestNode &&
    !latestNode.unrecorded &&
    !latestNode.woken &&
    latestNode.outcome?.status === TurnStatus.FAILED &&
    !hasLaterExternal(latestNode)
  ) {
    const userItem = itemByOffset.get(latestNode.start);
    if (
      userItem?.kind.case === "user" &&
      !userItem.kind.value.steer &&
      !userItem.kind.value.attachedTo
    ) {
      let at: string | undefined;
      if (latestNode.start === 0n && completeStart) {
        at = "";
      } else if (latestNode.start > 0n) {
        const prev = itemByOffset.get(latestNode.start - 1n);
        if (prev?.kind.case === "agent" && prev.id) at = prev.id;
      }
      if (at !== undefined) {
        const remove: FailedDeleteTarget = {
          kind: "rewind",
          item: userItem.id,
          at,
          turn: latestNode.id,
          expectedLastTurn: latestNode.id,
          epoch: latestNode.epoch,
        };
        const action: FailedMessageAction = { remove };
        const text = userItem.kind.value.text;
        if (!latestNode.attachments.length && text.trim().length > 0) {
          action.retry = { target: remove, text };
        }
        result.set(userItem.id, action);
      }
    }
  }

  return result;
}

export function editRewound(point: EditPoint, records: readonly Turn[]): boolean {
  return records.some(
    (r) =>
      r.id === point.turn &&
      (point.kind === "dismiss" ? r.dismissed : r.rewound) &&
      sameEpoch(r.epoch, point.epoch),
  );
}
