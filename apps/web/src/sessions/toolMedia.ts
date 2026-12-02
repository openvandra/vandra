import { ToolKind } from "@vandra/app";
import type { Entry, ToolImage } from "./model.ts";
import { type ShownFile, shownFiles } from "./shownFiles.ts";

// ToolMedia is what a tool call gave back to see: shown, the pictures in
// sight under its step; folded, those only its opened step shows; files,
// those an agent showed to download.
export interface ToolMedia {
  shown: ToolImage[];
  folded: ToolImage[];
  files: ShownFile[];
}

// toolMedia sorts a call's pictures. A picture an agent read for itself
// folds into its step, as it shows the user one by the Node's show_files
// tool; those it showed, screenshots and other tools' are in sight.
export function toolMedia(e: Entry & { kind: "tool" }): ToolMedia {
  if (!e.result) return { shown: [], folded: [], files: [] };
  const given = shownFiles(e.tool, e.result.output);
  const read = e.toolKind === ToolKind.READ;
  return {
    shown: [...(read ? [] : e.result.images), ...given.media],
    folded: read ? e.result.images : [],
    files: given.files,
  };
}
