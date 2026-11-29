import type { ToolImage } from "./model.ts";

// shownFiles are the files of the Node's machine an agent showed the user
// by the Node's show_files tool, as its output names them; none for
// another tool, or output that is not the tool's.
export function shownFiles(tool: string, output: string): ToolImage[] {
  if (!/(^|[_.])show_files$/.test(tool)) return [];
  let parsed: unknown;
  try {
    parsed = JSON.parse(output);
  } catch {
    return [];
  }
  const shown = (parsed as { shown?: unknown })?.shown;
  if (!Array.isArray(shown)) return [];
  const files: ToolImage[] = [];
  for (const s of shown) {
    if (typeof s !== "object" || s === null) continue;
    const f = s as Record<string, unknown>;
    const num = (v: unknown) => (typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0);
    if (typeof f.blob !== "string" || !f.blob.startsWith("image/")) continue;
    if (typeof f.type !== "string" || !/^(image|video)\//.test(f.type)) continue;
    files.push({
      blob: f.blob,
      mediaType: f.type,
      size: num(f.size),
      width: num(f.width),
      height: num(f.height),
      ...(typeof f.name === "string" ? { name: f.name } : {}),
    });
  }
  return files;
}
