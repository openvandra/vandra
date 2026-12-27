import type { Guest, QueuedMessage, TranslationCopy } from "@vandra/app";
import type { Entry } from "./model.ts";
import type { MdNode } from "./refMarkdown.ts";

export type SteerOccurrence = { index: number; total: number };

// A prompt and several steers can have the same translated text. The
// agent transcript orders steers within each turn, just as the Node does.
export function steerOccurrences(entries: readonly Entry[]) {
  const totals = new Map<string, number>();
  const occurrences = new Map<string, SteerOccurrence>();
  for (const e of entries) {
    if (e.kind !== "message" || !e.steer) continue;
    const index = totals.get(e.text) ?? 0;
    totals.set(e.text, index + 1);
    occurrences.set(e.id, { index, total: 0 });
  }
  for (const e of entries) {
    if (e.kind !== "message" || !e.steer) continue;
    const occurrence = occurrences.get(e.id);
    if (occurrence) occurrence.total = totals.get(e.text) ?? 0;
  }
  return occurrences;
}

export function outgoingCopy(
  copies: readonly TranslationCopy[],
  source: string,
  turn: string | undefined,
  steer?: SteerOccurrence | undefined,
) {
  const matches = copies.filter(
    (v) =>
      v.outgoing &&
      !v.uncertain &&
      !v.delivering &&
      v.steer === Boolean(steer) &&
      v.source === source &&
      (!turn || turn === v.turn),
  );
  // Do not guess the missing occurrence after rolling eviction.
  return matches.length === (steer?.total ?? 1) ? matches[steer?.index ?? 0] : undefined;
}

export function replyCopy(copies: readonly TranslationCopy[], item: string, text: string) {
  return copies.findLast(
    (v) => !v.outgoing && v.item === item && v.source && text.startsWith(v.source),
  );
}

// Preserve the agent's unprocessed suffix, including the whitespace
// that separates the last translated block from the current one.
export function translatedBody(copy: TranslationCopy, text: string) {
  return copy.source && text.startsWith(copy.source)
    ? copy.text + text.slice(copy.source.length)
    : text;
}

// A display copy cannot introduce a destination, even if it was cached
// by an older Node. Only explicit original web links are interactive.
export function originalWebLink(href: string, source: string) {
  if (!/^https?:\/\//i.test(href) || /[\s\\\p{Cc}]/u.test(href)) return false;
  let url: URL;
  try {
    url = new URL(href);
  } catch {
    return false;
  }
  if (url.username || url.password) return false;
  for (let offset = 0; offset < source.length; ) {
    const i = source.indexOf(href, offset);
    if (i === -1) return false;
    offset = i + href.length;
    if (
      (i === 0 || /[\s(<|]/.test(source[i - 1]!)) &&
      /^(?:[\s)>|]|[.,!?;:](?:\s|$)|$)/.test(source.slice(offset, offset + 2))
    )
      return true;
  }
  return false;
}

// A display copy is never a source of HTML or external resources.
// Code nodes are opaque even when their content resembles HTML.
export function passiveMarkdown(tree: MdNode) {
  if (!tree.children) return;
  for (const [index, child] of tree.children.entries()) {
    if (child.type === "html") tree.children[index] = { type: "text", value: child.value ?? "" };
    else if (child.type === "image" || child.type === "imageReference")
      tree.children[index] = { type: "text", value: child.alt ?? "" };
    else passiveMarkdown(child);
  }
}
export const remarkPassiveMarkdown = () => passiveMarkdown;

export function needsOriginalChoice(entry: QueuedMessage) {
  if (!entry.translation?.held) return false;
  const settings = entry.translation.settings;
  const base = (language: string) => language.toLowerCase().split("-")[0];
  return !settings || base(settings.mine) === base(settings.ai);
}

export function canSendOriginal(entry: QueuedMessage, own?: (guest: Guest | undefined) => boolean) {
  return needsOriginalChoice(entry) && (!own || own(entry.guest));
}
