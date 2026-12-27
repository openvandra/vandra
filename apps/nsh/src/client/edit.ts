import { SessionState, type Turn } from "@vandra/app";
import type { Snapshot } from "./client.ts";

export type EditPoint = { item: string; at: string; turn: string; text: string; epoch: Uint8Array };
export function editablePoints(state: Snapshot): ReadonlyMap<string, EditPoint> {
  const result = new Map<string, EditPoint>();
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
    (r) =>
      !r.rewound &&
      !r.woken &&
      r.epoch.length === state.transcriptEpoch.length &&
      r.epoch.every((b, i) => b === state.transcriptEpoch[i]),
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

export function editRewound(point: EditPoint, records: readonly Turn[]): boolean {
  return records.some(
    (r) =>
      r.id === point.turn &&
      r.rewound &&
      r.epoch.length === point.epoch.length &&
      r.epoch.every((b, i) => b === point.epoch[i]),
  );
}
