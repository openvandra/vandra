import type { MdNode } from "./refMarkdown.ts";

// Some agents (agy) link the files they wrote as file URLs. The renderer
// blocks file URLs outright, so one of this machine is written as the
// path it names, which shows as any other local path does. Another host's
// file URL is left as it is.
export function fileUrlPath(url: string): string | undefined {
  const m = /^file:\/\/(?:localhost)?(\/.*)$/i.exec(url);
  return m?.[1];
}

// fileLinks rewrites tree's file URL links, in place.
export function fileLinks(tree: MdNode) {
  if ((tree.type === "link" || tree.type === "definition") && tree.url) {
    const path = fileUrlPath(tree.url);
    if (path) tree.url = path;
  }
  for (const child of tree.children ?? []) fileLinks(child);
}

// remarkFileLinks is fileLinks as a remark plugin.
export const remarkFileLinks = () => fileLinks;
