import type { ComposerValue } from "@/components/composer";

// said is what a message says, without its files; a link is its address,
// a conversation or a new one to start the tag its mention holds.
export const said = (message: ComposerValue) =>
  message
    .map((part) => {
      if (typeof part === "string") return part;
      if (part.type === "attachment") return "";
      if (part.type === "link") return part.url;
      if (part.type === "quote")
        return `${part.text
          .split("\n")
          .map((line) => `> ${line}`)
          .join("\n")}\n\n`;
      if (part.trigger === "@" && part.id.startsWith("<vandra-")) return part.id;
      return part.trigger === "@" && /\s/.test(part.label)
        ? `@"${part.label}"`
        : part.trigger + part.label;
    })
    .join("");

// sentText is what a message sends as text: whitespace-only text goes as
// empty so file-only messages do not carry stray spaces or newlines.
export const sentText = (message: ComposerValue) => {
  const text = said(message);
  return text.trim() === "" ? "" : text;
};

const utf8 = new TextEncoder();

// filesAt is where each of a message's files sits in what it sends, by its
// chip's id: as a byte offset into sentText's UTF-8.
export function filesAt(message: ComposerValue): Map<string, number> {
  if (sentText(message) === "") return new Map();
  const at = new Map<string, number>();
  let bytes = 0;
  for (const part of message) {
    if (typeof part !== "string" && part.type === "attachment") at.set(part.id, bytes);
    else bytes += utf8.encode(said([part])).length;
  }
  return at;
}

// userMessageParts splits a user message into its displayable text (empty
// when whitespace-only) and which images sit inline versus above it.
export function userMessageParts<T extends { blob: string; at?: number }>(
  text: string,
  images: readonly T[] = [],
): { text: string; inText: T[]; above: T[] } {
  const shown = text.trim() === "" ? "" : text;
  const inText = shown ? images.filter((im) => im.at !== undefined) : [];
  const above = images.filter((im) => !inText.includes(im));
  return { text: shown, inText, above };
}

// textIndex is the index in text of the byte offset at into its UTF-8,
// its end if past it.
export function textIndex(text: string, at: number): number {
  let bytes = 0;
  let i = 0;
  for (const c of text) {
    if (bytes >= at) return i;
    bytes += utf8.encode(c).length;
    i += c.length;
  }
  return text.length;
}
