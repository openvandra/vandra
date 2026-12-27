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

// A successful voice replacement consumes the original prefill, never
// a revision typed before or during the rewind.
export function draftAfterEdit(
  edited: ComposerPart[],
  send?: EditSend,
  replaced?: string,
): ComposerPart[] {
  if (!send?.queued) return appendDraftParts(send?.spoken ?? [], edited);
  if (send.spoken && replaced !== undefined && edited.length === 1 && edited[0]?.text === replaced)
    return [];
  return send.spoken || edited !== send.typed ? edited : [];
}
