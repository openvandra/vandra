import { parseUri } from "@vandra/app";
import type { MdNode } from "./refMarkdown.ts";

// Links an agent writes bare. A vandra:// link in text, or as the whole of
// a code span, is the same link as one written in Markdown, so it shows as
// the chip of what it names. Only a link that parses is one: anything
// else, and anything in a link or a code block, stays as it is written.

// A link to a Network's resource: its ids are lower-case base32, its
// agents a-z0-9-. One going on with a host's, a port's or a fragment's
// characters (a relay, an invite) is left as written, not cut short.
const bare = /vandra:\/\/networks\/[a-z0-9/-]+(?![a-z0-9/#?:-]|\.[a-z0-9])/g;

const isUri = (s: string) => {
  try {
    parseUri(s);
    return true;
  } catch {
    return false;
  }
};

// A link with no words: the chip names what it links to.
const link = (url: string): MdNode => ({ type: "link", url, title: null, children: [] });

// holdUriEnd is text without an end that could still grow into another
// link while it streams.
export const holdUriEnd = (text: string) => text.replace(/`?vandra:\/\/[a-z0-9/-]*$/, "");

// linkUris turns tree's bare links into links, in place.
export function linkUris(tree: MdNode) {
  if (!tree.children || tree.type === "link" || tree.type === "linkReference") return;
  tree.children = tree.children.flatMap((child): MdNode[] => {
    if (child.type === "inlineCode" && child.value && isUri(child.value.trim()))
      return [link(child.value.trim())];
    if (child.type !== "text" || !child.value?.includes("vandra://")) {
      linkUris(child);
      return [child];
    }
    const value = child.value;
    const out: MdNode[] = [];
    let at = 0;
    for (const m of value.matchAll(bare)) {
      const url = m[0].replace(/\/+$/, "");
      if (!isUri(url)) continue;
      if (m.index > at) out.push({ type: "text", value: value.slice(at, m.index) });
      out.push(link(url));
      at = m.index + m[0].length;
    }
    if (at < value.length) out.push({ type: "text", value: value.slice(at) });
    return out;
  });
}

// remarkUriLinks is linkUris as a remark plugin.
export const remarkUriLinks = () => linkUris;
