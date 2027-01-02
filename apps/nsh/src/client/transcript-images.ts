import { create } from "@bufbuild/protobuf";
import { type Attachment, type Image, ImageSchema, type Item } from "@vandra/app";
import { isShownFilesCall, shownFiles } from "../views/shownFiles.ts";

type CachedShownImages = {
  tool: string;
  output: string;
  images: Image[];
};

const parsedResultCache = new WeakMap<Item, CachedShownImages>();

function cachedShownImages(item: Item, tool: string, output: string): Image[] {
  const cached = parsedResultCache.get(item);
  if (cached && cached.tool === tool && cached.output === output) return cached.images;
  const images = shownFiles(tool, output)
    .media.filter((entry) => entry.mediaType.startsWith("image/"))
    .map((entry) =>
      create(ImageSchema, {
        blob: entry.blob,
        mediaType: entry.mediaType,
        size: BigInt(entry.size),
        width: entry.width,
        height: entry.height,
      }),
    );
  parsedResultCache.set(item, { tool, output, images });
  return images;
}

export interface CollectTranscriptImagesOptions {
  includeShown?: boolean;
  requiredPrefix?: string;
}

// Index metadata for the bounded open transcript in reading order. Only
// measured rows consume preview slots. Direct metadata wins for shared ids.
export function collectTranscriptImages(
  items: readonly Item[],
  attachments: readonly Attachment[],
  byItem?: Readonly<Record<string, readonly Attachment[]>>,
  options?: CollectTranscriptImagesOptions,
): Image[] {
  const includeShown = options?.includeShown !== false;
  const requiredPrefix = options?.requiredPrefix;
  const shownToolsByCall = new Map<string, string>();
  if (includeShown) {
    for (const item of items) {
      if (item.kind.case === "toolCall" && isShownFilesCall(item.kind.value)) {
        shownToolsByCall.set(item.kind.value.callId, "file_show");
      }
    }
  }

  const images = new Map<string, Image>();
  const add = (image: Image, shown = false) => {
    if (!image.blob) return;
    if (requiredPrefix && !image.blob.startsWith(requiredPrefix)) return;
    const old = images.get(image.blob);
    if (!old) {
      images.set(image.blob, image);
      return;
    }
    // The same blob can appear as a complete tool card and as a sparse
    // user reference, in either order. Never erase known eligibility.
    const primary = shown ? old : image;
    const other = shown ? image : old;
    images.set(image.blob, {
      ...primary,
      mediaType: primary.mediaType || other.mediaType,
      size: primary.size || other.size,
      width: primary.width || other.width,
      height: primary.height || other.height,
    });
  };
  for (const item of items) {
    if (item.kind.case === "user") {
      // The sent tile uses the turn attachment first. Rank it beside the
      // transcript copy, not after every shown image in the conversation.
      for (const file of byItem?.[item.id] ?? []) if (file.image) add(file.image);
      for (const image of item.kind.value.images) add(image);
    } else if (item.kind.case === "toolResult") {
      for (const image of item.kind.value.images) add(image);
      if (includeShown) {
        const tool = shownToolsByCall.get(item.kind.value.callId);
        if (tool && item.kind.value.output) {
          for (const image of cachedShownImages(item, tool, item.kind.value.output))
            add(image, true);
        }
      }
    }
  }
  for (const attachment of attachments) {
    if (attachment.image) add(attachment.image);
  }

  return [...images.values()];
}
