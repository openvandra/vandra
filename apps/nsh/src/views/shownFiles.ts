export type ShownFile = { blob: string; name: string; mediaType: string; size: number };
export type ShownMedia = ShownFile & { width: number; height: number };

// Keep in sync with apps/web/src/sessions/shownFiles.ts (verified in shownFiles.test.ts).
export const SHOWN_FILES_TOOL = /(^|[_.])(file_show|turn_show|show_files)$/;
export const isShownFilesTool = (tool: string): boolean => SHOWN_FILES_TOOL.test(tool);

// TranscriptMedia only decodes raster images; videos route to `files` so users
// can download them cleanly instead of seeing an inline tile that errors on tap.
const inlineImageTypes = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);
const maxInline = 32 * 1024 * 1024;
const positiveInteger = (value: unknown): number =>
  typeof value === "number" && Number.isSafeInteger(value) && value > 0 ? value : 0;

function fallbackFileName(mediaType: string): string {
  const lower = mediaType.toLowerCase();
  if (lower.startsWith("video/mp4")) return "video.mp4";
  if (lower.startsWith("video/webm")) return "video.webm";
  if (lower.startsWith("video/quicktime")) return "video.mov";
  if (lower.startsWith("video/")) return "video";
  return "";
}

export function shownFiles(
  tool: string,
  output: string,
): { media: ShownMedia[]; files: ShownFile[] } {
  const result: { media: ShownMedia[]; files: ShownFile[] } = { media: [], files: [] };
  if (!isShownFilesTool(tool)) return result;
  let value: unknown;
  try {
    value = JSON.parse(output);
  } catch {
    return result;
  }
  if (!value || typeof value !== "object" || !("shown" in value) || !Array.isArray(value.shown))
    return result;
  for (const raw of value.shown) {
    if (!raw || typeof raw !== "object") continue;
    const entry = raw as Record<string, unknown>;
    if (
      typeof entry.blob !== "string" ||
      !entry.blob.startsWith("image/") ||
      typeof entry.type !== "string"
    )
      continue;
    const rawName = typeof entry.name === "string" ? entry.name.trim() : "";
    const file: ShownFile = {
      blob: entry.blob,
      name: rawName || fallbackFileName(entry.type),
      mediaType: entry.type,
      size: positiveInteger(entry.size),
    };
    if (inlineImageTypes.has(file.mediaType) && file.size <= maxInline)
      result.media.push({
        ...file,
        width: positiveInteger(entry.width),
        height: positiveInteger(entry.height),
      });
    else if (file.name) result.files.push(file);
  }
  return result;
}
