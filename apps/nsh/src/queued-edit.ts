import type { QueuedMessage } from "@vandra/app";
import type { ComposerPart } from "agentui/native";
import { appendDraftParts } from "./draft-parts.ts";

/** Whether the editor still holds only the untouched initial queued text. */
export function isUnchangedQueuedEdit(parts: ComposerPart[], initialShown: string): boolean {
  return (
    parts.length === 1 &&
    parts[0]?.text === initialShown &&
    !parts[0].attachment &&
    !parts[0].mention &&
    !parts[0].link &&
    !parts[0].quote
  );
}

/**
 * What to recover into the conversation draft when a queued edit ends
 * without being explicitly discarded or saved (navigation, unmount, or
 * the queued entry leaving the queue mid-edit).
 */
export function draftAfterQueuedEdit(
  edited: ComposerPart[],
  initialShown: string,
  spoken?: ComposerPart[],
): ComposerPart[] {
  const typed = isUnchangedQueuedEdit(edited, initialShown) ? [] : edited;
  return appendDraftParts(spoken ?? [], typed);
}

/**
 * What to keep in the draft after a queued edit save succeeds: nothing
 * normally, or any newer revision typed while the save was in flight.
 */
export function draftAfterQueuedSave(
  edited: ComposerPart[],
  submitted: ComposerPart[],
  initialShown: string,
  talk: boolean,
): ComposerPart[] {
  if (talk) return isUnchangedQueuedEdit(edited, initialShown) ? [] : edited;
  return edited !== submitted ? edited : [];
}

/**
 * Whether an active queued edit should be released because its entry left
 * the synced queue mirror. An unsynced mirror (`undefined`) keeps the edit.
 */
export function shouldReleaseQueuedEdit(
  entries: readonly QueuedMessage[] | undefined,
  id: bigint,
): boolean {
  return entries !== undefined && !entries.some((entry) => entry.id === id);
}
