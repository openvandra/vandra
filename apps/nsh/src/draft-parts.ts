import type { ComposerPart } from "agentui/native";

const hasContent = (parts: ComposerPart[]) =>
  parts.some((part) => (part.text != null ? part.text.length > 0 : true));

const hasInline = (parts: ComposerPart[]) =>
  parts.some((part) => !part.attachment && (part.text == null || part.text.length > 0));

/** Joins two draft values with a blank line when both carry inline content. */
export function appendDraftParts(first: ComposerPart[], second: ComposerPart[]): ComposerPart[] {
  if (!hasContent(first)) return second;
  if (!hasContent(second)) return first;
  if (!hasInline(first) || !hasInline(second)) return [...first, ...second];
  return [...first, { text: "\n\n" }, ...second];
}

export type EditSend = { typed: ComposerPart[]; spoken?: ComposerPart[]; queued?: boolean };

// A voice send queues only the spoken parts. The editor still owns all
// typed text, even if it has not changed since the rewind started.
export function draftAfterEdit(edited: ComposerPart[], send?: EditSend): ComposerPart[] {
  if (!send?.queued) return appendDraftParts(send?.spoken ?? [], edited);
  return send.spoken || edited !== send.typed ? edited : [];
}
