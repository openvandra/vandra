export type ShownFile = { blob: string; name: string; mediaType: string; size: number };
export type ShownMedia = ShownFile & { width: number; height: number };
export type ShownFilesCall = {
  tool: string;
  nodeTool?: string;
  title?: string;
  input?: string;
};

export const SHOWN_FILES_TOOL = /(^|[_.])(file_show|turn_show|show_files)$/;
const SHOWN_FILES_NAME = /^(file_show|turn_show|show_files)$/;
const ACP_OLD_SHOWN_TITLE = /^Run mcp_vandra_(file_show|turn_show|show_files)$/;
const ACP_NEW_SHOWN_TITLE = /^MCP Tool (file_show|turn_show|show_files)$/;

export const isShownFilesTool = (tool: string): boolean => SHOWN_FILES_TOOL.test(tool);

// Recognize Node file_show calls across native MCP names and ACP's wrapped shapes
// (internal/app/acpagent/permission.go), rejecting foreign servers.
export function isShownFilesCall(call: ShownFilesCall): boolean {
  if (call.nodeTool && SHOWN_FILES_NAME.test(call.nodeTool)) return true;
  if (isShownFilesTool(call.tool)) return true;
  const title = call.title ?? "";
  if (call.tool === "other" && ACP_OLD_SHOWN_TITLE.test(title)) return true;
  const matched = call.tool === "execute" ? ACP_NEW_SHOWN_TITLE.exec(title)?.[1] : undefined;
  if (!matched || !call.input) return false;
  try {
    const parsed = JSON.parse(call.input) as { ServerName?: unknown; ToolName?: unknown };
    return parsed?.ServerName === "vandra" && parsed?.ToolName === matched;
  } catch {
    return false;
  }
}

// TranscriptMedia only decodes raster images; videos route to `files` so users
// can download them cleanly instead of seeing an inline tile that errors on tap.
const inlineImageTypes = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);
const maxInline = 32 * 1024 * 1024;
const positiveInteger = (value: unknown): number =>
  typeof value === "number" && Number.isSafeInteger(value) && value > 0 ? value : 0;

function normalizeMediaType(mediaType: string): string {
  return mediaType.split(";")[0]?.trim().toLowerCase() ?? "";
}

function fallbackFileName(mediaType: string): string {
  const lower = normalizeMediaType(mediaType);
  if (lower === "video/mp4") return "video.mp4";
  if (lower === "video/webm") return "video.webm";
  if (lower === "video/quicktime") return "video.mov";
  if (lower.startsWith("video/")) return "video";
  return "";
}

function parseShownOutput(output: string): { media: ShownMedia[]; files: ShownFile[] } {
  const result: { media: ShownMedia[]; files: ShownFile[] } = { media: [], files: [] };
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
    const mediaType = normalizeMediaType(entry.type);
    if (!mediaType) continue;
    const rawName = typeof entry.name === "string" ? entry.name.trim() : "";
    const file: ShownFile = {
      blob: entry.blob,
      name: rawName || fallbackFileName(mediaType),
      mediaType,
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

export function shownFiles(
  tool: string,
  output: string,
): { media: ShownMedia[]; files: ShownFile[] } {
  if (!isShownFilesTool(tool)) return { media: [], files: [] };
  return parseShownOutput(output);
}

export function shownFilesForCall(
  call: ShownFilesCall,
  output: string,
): { media: ShownMedia[]; files: ShownFile[] } {
  if (!isShownFilesCall(call)) return { media: [], files: [] };
  return parseShownOutput(output);
}
