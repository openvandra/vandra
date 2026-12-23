import {
  type ScheduledWakeup,
  type Session,
  SessionState,
  type TurnNote,
  type TurnOutcome,
  WakeupKind,
  WakeupsStopReason,
} from "@vandra/app";
import { t } from "../shared/messages.ts";
import { moment } from "./moment.ts";

// noteOf is what the Node says happened after the turn of outcome, if of a
// kind known here.
export function noteOf(outcome: TurnOutcome | undefined): TurnNote | undefined {
  return outcome?.note?.kind.case ? outcome.note : undefined;
}

// sessionNote is what the session says of itself below the conversation.
export function sessionNote(s: Session): TurnNote | undefined {
  return s.state === SessionState.IDLE ? noteOf(s.lastTurn) : undefined;
}

// noteText words note: what happened and why, what was lost, and how to
// get it back, each on a line.
export function noteText(note: TurnNote): string {
  if (note.kind.case !== "wakeupsStopped") return "";
  const { reason, most, wakeups, more, incomplete } = note.kind.value;
  const at = moment(Number(note.atMs));
  const lines = [
    reason === WakeupsStopReason.TOO_MANY
      ? t("note.wakeupsTooMany", { at, n: most })
      : reason === WakeupsStopReason.MEMORY
        ? t("note.wakeupsMemory", { at })
        : t("note.wakeupsStopped", { at }),
    ...wakeups.map((w) => `· ${wakeupText(w)}`),
  ];
  if (more > 0) lines.push(`· ${t("note.moreWakeups", { n: more })}`);
  if (incomplete) lines.push(t("note.wakeupsIncomplete"));
  lines.push(t("note.wakeupsBack"));
  return lines.join("\n");
}

function wakeupText(w: ScheduledWakeup): string {
  const kind =
    w.kind === WakeupKind.RECURRING
      ? t("note.recurring")
      : w.kind === WakeupKind.SELF
        ? t("note.onceSelf")
        : t("note.once");
  const due = w.dueMs > 0n ? t("note.due", { at: moment(Number(w.dueMs)) }) : t("note.dueUnknown");
  return `${kind} · ${due}`;
}
