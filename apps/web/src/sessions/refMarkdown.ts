import { type RefTag, refLabel, refPrefix, scanRefs } from "@vandra/app";
import { holdUriEnd } from "./uriLinks.ts";

// Tags in Markdown. Before Markdown sees a text, each tag, each span that
// only looked like one, and each private-use character used here is
// replaced by a marker no Markdown syntax touches: U+E000, the text's
// nonce, ":", an index, U+E001. After parsing, remarkRefs puts back what
// each marker stands for: a valid tag in text becomes a link to
// vandra-ref:<nonce>/<index>, which the link renderer swaps for its chip;
// anything else gets its exact source back. Text cannot forge a marker: it
// does not know the nonce, and its own private-use characters are masked.

// The private-use characters around a marker.
const open = String.fromCharCode(0xe000);
const close = String.fromCharCode(0xe001);
const privateUse = new RegExp(`[${open}${close}]`, "g");

export interface MaskedSpan {
  source: string;
  tag?: RefTag;
}

export interface Masked {
  text: string;
  // spans are what each marker stands for, by its index.
  spans: MaskedSpan[];
}

// refLinkProtocol is the scheme of the links tags become.
export const refLinkProtocol = "vandra-ref";

// newNonce draws a text's nonce.
export const newNonce = () =>
  Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => (b % 36).toString(36)).join("");

// maskRefs masks text's tags for Markdown. While it streams, an end that
// could still become a tag or another link is held back until it can no
// longer.
export function maskRefs(text: string, nonce: string, streaming: boolean): Masked {
  if (streaming) {
    text = holdUriEnd(text);
    const at = text.lastIndexOf("<");
    if (at >= 0 && refPrefix(text.slice(at))) text = text.slice(0, at);
  }
  if (!text.includes("<vandra-") && !text.includes(open) && !text.includes(close))
    return { text, spans: [] };
  const spans: MaskedSpan[] = [];
  // Identical spans share a marker, so labels that hold one still match.
  const index = new Map<string, number>();
  const mark = (source: string, tag?: RefTag) => {
    const key = (tag ? "t" : "l") + source;
    let i = index.get(key);
    if (i === undefined) {
      i = spans.length;
      spans.push(tag ? { source, tag } : { source });
      index.set(key, i);
    }
    return `${open}${nonce}:${i}${close}`;
  };
  const protect = (s: string) => s.replace(privateUse, (c) => mark(c));
  let out = "";
  let at = 0;
  for (const s of scanRefs(text)) {
    out += protect(text.slice(at, s.start)) + mark(text.slice(s.start, s.end), s.tag);
    at = s.end;
  }
  out += protect(text.slice(at));
  return { text: out, spans };
}

// The parts of a Markdown tree remarkRefs reads.
export type MdNode = {
  type: string;
  value?: string;
  url?: string;
  title?: string | null;
  alt?: string | null;
  lang?: string | null;
  meta?: string | null;
  children?: MdNode[];
};

// refsByNonce holds each rendered text's spans, by its nonce: a plugin's
// options are kept with the parser, so they carry only the nonce.
export const refsByNonce = new Map<string, Masked>();

const markers = (nonce: string) => new RegExp(`${open}${nonce}:(\\d+)${close}`, "g");

// remarkRefs puts back what the markers of the text with nonce stand for.
export function remarkRefs(options: { nonce: string }) {
  return (tree: MdNode) => {
    const masked = refsByNonce.get(options.nonce);
    if (masked?.spans.length) restoreTree(tree, masked.spans, options.nonce);
  };
}

// restoreTree restores tree in place; exported for tests.
export function restoreTree(tree: MdNode, spans: readonly MaskedSpan[], nonce: string) {
  const re = markers(nonce);
  const source = (s: string) => s.replace(re, (_, i: string) => spans[Number(i)]?.source ?? "");
  const label = (s: string) =>
    s.replace(re, (_, i: string) => {
      const span = spans[Number(i)];
      return span?.tag ? refLabel(span.tag) : (span?.source ?? "");
    });
  const html = (s: string) =>
    s.replace(re, (_, i: string) => escapeHtml(spans[Number(i)]?.source ?? ""));
  const walk = (node: MdNode, inLink: boolean) => {
    switch (node.type) {
      case "code":
      case "inlineCode":
      case "math":
      case "inlineMath":
        if (node.value) node.value = source(node.value);
        break;
      case "html":
        if (node.value) node.value = html(node.value);
        break;
    }
    for (const k of ["url", "title", "lang", "meta"] as const) {
      const v = node[k];
      if (typeof v === "string") node[k] = source(v);
    }
    if (typeof node.alt === "string") node.alt = label(node.alt);
    if (!node.children) return;
    const linked = inLink || node.type === "link" || node.type === "linkReference";
    node.children = node.children.flatMap((child) => {
      if (child.type !== "text" || !child.value) {
        walk(child, linked);
        return [child];
      }
      return splitText(child.value, re, spans, nonce, linked);
    });
  };
  walk(tree, false);
}

// splitText is a text node's value as text and, outside links, tags' links.
function splitText(
  value: string,
  re: RegExp,
  spans: readonly MaskedSpan[],
  nonce: string,
  inLink: boolean,
): MdNode[] {
  const out: MdNode[] = [];
  let text = "";
  let at = 0;
  for (const m of value.matchAll(re)) {
    const i = Number(m[1]);
    const span = spans[i];
    text += value.slice(at, m.index);
    at = m.index + m[0].length;
    if (span?.tag && !inLink) {
      if (text) out.push({ type: "text", value: text });
      text = "";
      out.push({
        type: "link",
        url: `${refLinkProtocol}:${nonce}/${i}`,
        title: null,
        children: [{ type: "text", value: refLabel(span.tag) }],
      });
    } else text += span?.tag ? refLabel(span.tag) : (span?.source ?? "");
  }
  text += value.slice(at);
  if (text) out.push({ type: "text", value: text });
  return out;
}

const escapeHtml = (s: string) =>
  s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]!);

// refLink reads a tag's link back: what it stands for, or nothing for a
// link no text masked here made.
export function refLink(href: string): MaskedSpan | undefined {
  const m = new RegExp(`^${refLinkProtocol}:([0-9a-z]+)/(\\d+)$`).exec(href);
  if (!m) return undefined;
  const span = refsByNonce.get(m[1]!)?.spans[Number(m[2])];
  return span?.tag ? span : undefined;
}
