import type { FoundFile } from "@vandra/app";
import type { ComposerSuggestion } from "@/components/composer";

export const fileItem = (file: FoundFile): ComposerSuggestion => ({
  id: file.path,
  label: file.path,
  detail: parentFolder(file.path),
  highlight: [...file.highlight],
});

const parentFolder = (path: string) => path.slice(0, Math.max(0, path.lastIndexOf("/")));

// latestQuery keeps an answer only until the next query or close.
export function latestQuery() {
  let revision = 0;
  return {
    next(query: string | null) {
      const asked = ++revision;
      return () => query !== null && asked === revision;
    },
  };
}
