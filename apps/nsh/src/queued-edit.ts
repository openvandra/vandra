import { parseRefs, type QueuedMessage, refLabel } from "@vandra/app";
import type { ComposerPart } from "agentui/native";
import { appendDraftParts } from "./draft-parts.ts";

/**
 * Splits a queued message's raw text into ComposerParts so every
 * `<vandra-ref .../>` and `<vandra-start .../>` tag renders as an atomic
 * mention chip (deletable as a whole, never partially edited) while keeping
 * its verbatim tag in `mention.id` for submission and draft recovery.
 */
export function queuedEditParts(text: string): ComposerPart[] {
  if (!text) return [];
  return parseRefs(text).map((part): ComposerPart => {
    if (!part.tag) return { text: part.source };
    return {
      mention: {
        trigger: "@",
        id: part.source,
        label: refLabel(part.tag) || "…",
      },
    };
  });
}

function samePart(a: ComposerPart, b: ComposerPart): boolean {
  if (Boolean(a.mention) !== Boolean(b.mention)) return false;
  if (a.mention && b.mention) {
    return (
      a.mention.trigger === b.mention.trigger &&
      a.mention.id === b.mention.id &&
      a.mention.label === b.mention.label
    );
  }
  if (a.attachment || b.attachment || a.link || b.link || a.quote || b.quote) return false;
  return (a.text ?? "") === (b.text ?? "");
}

/** Whether the editor still holds only the untouched initial queued parts. */
export function isUnchangedQueuedEdit(parts: ComposerPart[], initial: ComposerPart[]): boolean {
  return parts.length === initial.length && parts.every((part, i) => samePart(part, initial[i]!));
}

/** Whether two part lists hold the same content, regardless of array identity. */
export function sameParts(a: ComposerPart[], b: ComposerPart[]): boolean {
  return a === b || isUnchangedQueuedEdit(a, b);
}

export type QueuedEditAttempt = {
  typed: ComposerPart[];
  spoken?: ComposerPart[];
  pending?: boolean;
  newer?: boolean;
};

/**
 * What to recover into the conversation draft when a queued edit ends
 * without being explicitly discarded or saved (navigation, unmount, or
 * the queued entry leaving the queue mid-edit).
 *
 * While a save is in flight (`attempt.pending`), the submitted revision is
 * deferred to the save's failure handler so a successful save never leaves
 * a duplicate copy in the draft.
 */
export function draftAfterQueuedEdit(
  edited: ComposerPart[],
  initial: ComposerPart[],
  attempt?: QueuedEditAttempt,
): ComposerPart[] {
  if (attempt?.pending) {
    if (attempt.spoken) return isUnchangedQueuedEdit(edited, initial) ? [] : edited;
    return sameParts(edited, attempt.typed) ? [] : edited;
  }
  const typed = isUnchangedQueuedEdit(edited, initial) ? [] : edited;
  return appendDraftParts(attempt?.spoken ?? [], typed);
}

/**
 * What to keep in the draft after a queued edit save succeeds: nothing
 * normally, or any newer revision typed while the save was in flight.
 */
export function draftAfterQueuedSave(
  edited: ComposerPart[],
  submitted: ComposerPart[],
  initial: ComposerPart[],
  talk: boolean,
): ComposerPart[] {
  if (talk) return isUnchangedQueuedEdit(edited, initial) ? [] : edited;
  return sameParts(edited, submitted) ? [] : edited;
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
