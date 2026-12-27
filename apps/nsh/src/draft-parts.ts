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
