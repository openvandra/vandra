import type { ToolImage } from "./model.ts";

// A file the user attached to a message not handed to its agent yet: its
// type as the Node found it, if it took the message.
export type Attached = { blob: string; name: string; mediaType?: string; size?: bigint };

const imageName = /\.(png|jpe?g|gif|webp|avif|heic|heif|bmp)$/i;

// isImage says whether a is a picture: by its type where the Node found
// one, else by its name.
const isImage = (a: Attached) =>
  a.mediaType ? a.mediaType.startsWith("image/") : imageName.test(a.name);

// queuedImages are the pictures among attachments, to read as thumbnails.
export const queuedImages = (attachments: Attached[]): ToolImage[] =>
  attachments.filter(isImage).map((a) => ({
    blob: a.blob,
    mediaType: a.mediaType ?? "",
    size: Number(a.size ?? 0),
    width: 0,
    height: 0,
  }));

// queueThumbs are a queued message's attachments as its row shows them: a
// picture by its thumbnail once read, any other file as a file.
export const queueThumbs = (attachments: Attached[], srcs: Record<string, string>) =>
  attachments.map((a, i) => {
    const src = srcs[a.blob];
    return isImage(a)
      ? { id: `${i}`, name: a.name, kind: "image" as const, ...(src ? { src } : {}) }
      : { id: `${i}`, name: a.name, kind: "file" as const };
  });
