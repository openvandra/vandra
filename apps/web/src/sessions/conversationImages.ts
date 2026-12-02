import { t } from "../shared/messages.ts";
import type { ToolImage } from "./model.ts";
import { shownFiles } from "./shownFiles.ts";
import type { Row } from "./turns.ts";

// ConversationImage is a picture the conversation shows: n is its place
// among the of pictures of its message or tool call, from 1; tool names
// the call that gave it back, none for the user's own.
export type ConversationImage = { image: ToolImage; n: number; of: number; tool?: string };

// imageAlt names an image by its own name, one an agent showed has, else
// by where it is from, and by its place there only where there are
// several. A tool that read a file is named by the file's name: images
// read from one folder share all of its path but that.
export const imageAlt = ({ image, n, of, tool }: ConversationImage) => {
  if (image.name) return image.name;
  const from = tool === undefined ? undefined : fileName(tool);
  return of > 1
    ? t("image.alt", { n, tool: from ?? t("image.yours") })
    : (from ?? t("image.yourOwn"));
};

// absolute matches a lone file path: from the root, home or a drive.
const absolute = /^(?:~?\/|[A-Za-z]:\\).*[^/\\]$/;

// fileName is the last part of title where title is a path, else title.
const fileName = (title: string) =>
  absolute.test(title)
    ? title.slice(Math.max(title.lastIndexOf("/"), title.lastIndexOf("\\")) + 1)
    : title;

// conversationImages lists the pictures the conversation shows, in its
// order: the user's, those tools gave back and those agents showed by
// show_files, once the Node holds them.
// One shown twice is listed where it is first.
export function conversationImages(rows: readonly Row[]): ConversationImage[] {
  const out: ConversationImage[] = [];
  const seen = new Set<string>();
  const add = (images: readonly ToolImage[] | undefined, tool?: string) =>
    images?.forEach((image, i) => {
      if (!image.blob || seen.has(image.blob)) return;
      seen.add(image.blob);
      out.push({ image, n: i + 1, of: images.length, ...(tool === undefined ? {} : { tool }) });
    });
  for (const row of rows) {
    if (row.kind === "user") add(row.entry.images);
    if (row.kind !== "turn") continue;
    for (const e of row.entries) {
      if (e.kind === "message" && e.role === "user") add(e.images);
      if (e.kind === "tool" && e.result) {
        add(e.result.images, e.title || e.tool);
        add(shownFiles(e.tool, e.result.output).media, e.title || e.tool);
      }
    }
  }
  return out;
}

// StripItem is an image in the overlay's strip: its thumbnail once read,
// loading while it is.
export type StripItem = { id: string; label: string; thumbnail?: string; loading?: boolean };

// stripItems lists every image of the conversation for the overlay's
// strip, in order, read or not: srcs are those read and still held, a
// failed one none, reading those being read.
export function stripItems(
  all: readonly ConversationImage[],
  srcs: Readonly<Record<string, string>>,
  reading: ReadonlySet<string>,
  label: (image: ConversationImage) => string,
  failed: string,
): StripItem[] {
  return all.map((c) => {
    const src = srcs[c.image.blob];
    return {
      id: c.image.blob,
      label: label(c),
      ...(src !== undefined && src !== failed ? { thumbnail: src } : {}),
      ...(reading.has(c.image.blob) ? { loading: true } : {}),
    };
  });
}

// toRead are the images the strip reads ahead around the one at: at most
// max, and only those unasked allows, as listing an image read only when
// the reader asks does not ask for it.
export function toRead(
  all: readonly ConversationImage[],
  at: number,
  max: number,
  unasked: (image: ConversationImage) => boolean,
): ConversationImage[] {
  return around(all, at, max).filter(unasked);
}

// around is at most max of list, those nearest at, in their order.
export function around<T>(list: readonly T[], at: number, max: number): T[] {
  if (list.length <= max) return [...list];
  const start = Math.min(Math.max(0, at - Math.floor(max / 2)), list.length - max);
  return list.slice(start, start + max);
}
