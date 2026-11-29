import { type ComposerValue, composerText } from "@/components/composer";

// said is what a message says, without its files; a link is its address,
// a conversation or a new one to start the tag its mention holds.
export const said = (message: ComposerValue) =>
  composerText(message, (chip) => {
    if (chip.type === "attachment") return "";
    if (chip.type === "link") return chip.url;
    if (chip.type === "quote") return composerText([chip]);
    if (chip.trigger === "@" && chip.id.startsWith("<vandra-")) return chip.id;
    return chip.trigger === "@" && /\s/.test(chip.label)
      ? `@"${chip.label}"`
      : chip.trigger + chip.label;
  });

const utf8 = new TextEncoder();

// filesAt is where each of a message's files sits in what it says, by its
// chip's id: as a byte offset into said's UTF-8.
export function filesAt(message: ComposerValue): Map<string, number> {
  const at = new Map<string, number>();
  let bytes = 0;
  for (const part of message) {
    if (typeof part !== "string" && part.type === "attachment") at.set(part.id, bytes);
    else bytes += utf8.encode(said([part])).length;
  }
  return at;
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
