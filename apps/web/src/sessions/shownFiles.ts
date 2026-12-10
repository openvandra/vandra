import type { ToolImage } from "./model.ts";

// ShownFile is a file an agent showed the user that is not shown in the
// conversation but downloaded, read by blob name.
export interface ShownFile {
  blob: string;
  name: string;
  mediaType: string;
  size: number;
}

// showable are the pictures and videos shown in the conversation, as the
// Node tells them by their bytes.
const showable = new Set([
  "image/png",
  "image/jpeg",
  "image/gif",
  "image/webp",
  "video/mp4",
  "video/webm",
]);

// maxInline is the largest picture or video read whole to show, as the
// Node makes smaller copies of; a larger one is downloaded, as any file.
export const maxInline = 32 << 20;

// shownFiles are the files of the Node's machine an agent showed the user
// by the Node's file_show tool (show_files and turn_show in older
// conversations), as its output names them: media, the
// pictures and videos shown in the conversation, and files, the others,
// to download. None for another tool, or output that is not the tool's.
export function shownFiles(
  tool: string,
  output: string,
): { media: ToolImage[]; files: ShownFile[] } {
  const none = { media: [], files: [] };
  if (!/(^|[_.])(file_show|turn_show|show_files)$/.test(tool)) return none;
  let parsed: unknown;
  try {
    parsed = JSON.parse(output);
  } catch {
    return none;
  }
  const shown = (parsed as { shown?: unknown })?.shown;
  if (!Array.isArray(shown)) return none;
  const media: ToolImage[] = [];
  const files: ShownFile[] = [];
  for (const s of shown) {
    if (typeof s !== "object" || s === null) continue;
    const f = s as Record<string, unknown>;
    const num = (v: unknown) => (typeof v === "number" && Number.isSafeInteger(v) && v > 0 ? v : 0);
    if (typeof f.blob !== "string" || !f.blob.startsWith("image/")) continue;
    if (typeof f.type !== "string") continue;
    const name = typeof f.name === "string" ? f.name : "";
    const size = num(f.size);
    if (showable.has(f.type) && size <= maxInline) {
      media.push({
        blob: f.blob,
        mediaType: f.type,
        size,
        width: num(f.width),
        height: num(f.height),
        ...(name ? { name } : {}),
      });
    } else if (name) {
      files.push({ blob: f.blob, name, mediaType: f.type, size });
    }
  }
  return { media, files };
}
