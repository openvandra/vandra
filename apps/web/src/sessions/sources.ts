import { ToolKind } from "@vandra/app";
import type { Entry } from "./model.ts";

export type Source = { host: string; url: string };

// sources are the sites a turn read pages of, in the order it first read
// each: the first page read there stands for the site. A page that failed
// to load is not one.
export function sources(entries: Entry[]): Source[] {
  const seen = new Map<string, Source>();
  for (const e of entries) {
    if (
      e.kind !== "tool" ||
      e.toolKind !== ToolKind.FETCH ||
      e.inputTruncated ||
      e.result?.error !== false
    )
      continue;
    const url = pageUrl(e.input);
    if (url && !seen.has(url.host)) seen.set(url.host, { host: url.host, url: url.href });
  }
  return [...seen.values()];
}

function pageUrl(input: string): URL | undefined {
  try {
    const url: unknown = (JSON.parse(input) as { url?: unknown })?.url;
    if (typeof url !== "string") return undefined;
    const parsed = new URL(url);
    return parsed.protocol === "https:" || parsed.protocol === "http:" ? parsed : undefined;
  } catch {
    return undefined;
  }
}
