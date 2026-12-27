import type { FoundFiles } from "@vandra/app";
import type { ComposerSuggestion } from "agentui/native";
import { cleanup, signal } from "nsh";

export function fileSuggestions(
  find: (text: string) => Promise<FoundFiles>,
  enabled: () => boolean,
) {
  const files = signal<ComposerSuggestion[]>([]);
  const status = signal<"ready" | "loading" | "failed">("ready");
  let revision = 0;
  let pending: string | null = null;
  let busy = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  cleanup(() => {
    revision++;
    pending = null;
    if (timer !== undefined) clearTimeout(timer);
  });
  const search = async () => {
    if (busy || pending === null) return;
    busy = true;
    const generation = revision;
    const text = pending;
    pending = null;
    try {
      const result = await find(text);
      if (generation === revision) {
        files.set(
          result.files
            .slice(0, 30)
            .map((file) => ({ trigger: "@", id: file.path, label: file.path })),
        );
        status.set("ready");
      }
    } catch {
      if (generation === revision) status.set("failed");
    } finally {
      busy = false;
      if (pending !== null) void search();
    }
  };
  const query = (text: string | null) => {
    revision++;
    if (timer !== undefined) clearTimeout(timer);
    files.set([]);
    pending = null;
    status.set("ready");
    if (text === null || text.length > 256 || !enabled()) return;
    pending = text;
    status.set("loading");
    timer = setTimeout(() => void search(), 100);
  };
  return { items: files, query, status };
}
