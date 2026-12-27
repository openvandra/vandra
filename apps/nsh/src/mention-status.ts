import { mentionFileList } from "./views/mentionSuggestions.ts";

export function mentionStatus(
  query: string | null,
  path: readonly string[],
  conversations: readonly { label: string }[],
  files: "ready" | "loading" | "failed",
): "ready" | "loading" | "failed" {
  if (query === null) return "ready";
  if (path[0] === mentionFileList) return files;
  if (path.length || query === "") return "ready";
  // Composer matches labels by case-insensitive substring, without trimming.
  const needle = query.toLowerCase();
  return conversations.some((item) => item.label.toLowerCase().includes(needle)) ? "ready" : files;
}
