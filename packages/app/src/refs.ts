// Tags that carry structure through text agents read and write, read and
// written as the Node does (internal/app/internal/refs; vectors in
// testdata/vectors/refs).
//
// <vandra-ref uri="…" title="…" agent="…" project="…" node="…"/> names what
// a vandra URI names, with what it was called when written. It only
// describes: its other attributes are the writer's words, never used to
// route, authorise, or choose what to read.
//
// <vandra-start uri="…" provider="…" model="…" effort="…" cwd="…"
// provider-name="…" project="…" node="…"/> asks for a session of an agent
// (an agent URI) to be started, with session_start's arguments.

import { parseUri } from "./links.ts";
import { type Uri, UriError } from "./uri.ts";

export type RefName = "ref" | "start";

const openers: Record<RefName, string> = { ref: "<vandra-ref", start: "<vandra-start" };
export const maxRefTag = 4096;
export const maxRefTags = 64;
const maxKey = 32;
const ellipsis = "…";

export const refKeys = ["uri", "title", "agent", "project", "node"] as const;
export const startKeys = [
  "uri",
  "provider",
  "model",
  "effort",
  "cwd",
  "provider-name",
  "project",
  "node",
] as const;
const described = new Set(["title", "agent", "project", "node", "provider-name"]);

export interface RefTag {
  name: RefName;
  // attrs holds the tag's known keys, decoded.
  attrs: Readonly<Record<string, string>>;
  // uri is the parsed uri, unset for a well-formed one of a kind not known
  // here, which is never compared.
  uri?: Uri;
}

// A part of a text: a literal run or a tag, with its source either way.
export interface RefPart {
  source: string;
  tag?: RefTag;
}

const utf8 = new TextEncoder();
const bytes = (s: string) => utf8.encode(s).length;

// wellFormed says whether s has no lone surrogate, which UTF-8 cannot hold.
const wellFormed = (s: string) =>
  !/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/.test(s);

// A candidate span of a text: a valid tag, or literal text that only
// looked like one.
export interface RefSpan {
  start: number;
  end: number;
  tag?: RefTag;
}

// scanRefs finds the candidates of text in order: tags, the first 64 valid
// ones, and the rest as literal spans.
export function scanRefs(text: string): RefSpan[] {
  const spans: RefSpan[] = [];
  let count = 0;
  let i = 0;
  while (i < text.length) {
    const start = text.indexOf("<", i);
    if (start < 0) break;
    const end = candidate(text, start);
    if (end === undefined) {
      i = start + 1;
      continue;
    }
    const tag = count < maxRefTags ? parseTag(text.slice(start, end)) : undefined;
    if (tag) count++;
    spans.push(tag ? { start, end, tag } : { start, end });
    i = end;
  }
  return spans;
}

// parseRefs splits text into literal runs and tags; joining the parts'
// sources gives back text.
export function parseRefs(text: string): RefPart[] {
  const parts: RefPart[] = [];
  let literal = 0;
  for (const s of scanRefs(text)) {
    if (!s.tag) continue;
    if (literal < s.start) parts.push({ source: text.slice(literal, s.start) });
    parts.push({ source: text.slice(s.start, s.end), tag: s.tag });
    literal = s.end;
  }
  if (literal < text.length) parts.push({ source: text.slice(literal) });
  return parts;
}

// refPrefix says whether text could still become a tag as more is
// written: a prefix of an opener, or an open candidate with no line break
// within the bound.
export function refPrefix(text: string): boolean {
  if (Object.values(openers).some((o) => o.startsWith(text))) return text.length > 0;
  const opener = Object.values(openers).find((o) => text.startsWith(o));
  if (!opener) return false;
  const next = text[opener.length];
  if (next !== undefined && next !== " " && next !== "\t" && next !== "/") return false;
  return !/[\r\n<]/.test(text.slice(1)) && !text.includes("/>") && bytes(text) <= maxRefTag;
}

// candidate is where the candidate starting at text[start] ends, if an
// opener starts there.
function candidate(text: string, start: number): number | undefined {
  const opener = [openers.ref, openers.start].find((o) => text.startsWith(o, start));
  if (!opener) return undefined;
  const next = text[start + opener.length];
  if (next !== undefined && next !== " " && next !== "\t" && next !== "/") return undefined;
  let end = text.length;
  for (let k = start + 1; k < text.length; k++) {
    const c = text[k];
    if (c === "/" && text[k + 1] === ">") {
      end = k + 2;
      break;
    }
    if (c === "\n" || c === "\r" || c === "<") {
      end = k;
      break;
    }
  }
  if (bytes(text.slice(start, end)) > maxRefTag) {
    // The last whole character within the bound.
    let size = 0;
    let k = start;
    while (k < end) {
      const cp = text.codePointAt(k)!;
      const w = cp < 0x80 ? 1 : cp < 0x800 ? 2 : cp < 0x10000 ? 3 : 4;
      if (size + w > maxRefTag) break;
      size += w;
      k += cp >= 0x10000 ? 2 : 1;
    }
    end = k;
  }
  return end;
}

const keyPattern = /^[a-z-]{1,32}$/;

function parseTag(s: string): RefTag | undefined {
  if (!s.endsWith("/>") || !wellFormed(s)) return undefined;
  const name: RefName = s.startsWith(openers.start) ? "start" : "ref";
  let rest = s.slice(openers[name].length, -2);
  const attrs: Record<string, string> = {};
  const seen = new Set<string>();
  for (;;) {
    const trimmed = rest.replace(/^[ \t]+/, "");
    if (trimmed === "") break;
    if (trimmed.length === rest.length) return undefined;
    rest = trimmed;
    const eq = rest.indexOf("=");
    if (eq < 1 || eq > maxKey || rest[eq + 1] !== '"') return undefined;
    const key = rest.slice(0, eq);
    if (!keyPattern.test(key)) return undefined;
    rest = rest.slice(eq + 2);
    const q = rest.indexOf('"');
    if (q < 1 || seen.has(key)) return undefined;
    seen.add(key);
    const value = decode(rest.slice(0, q));
    if (value === undefined || bytes(value) > limit(key)) return undefined;
    rest = rest.slice(q + 1);
    if (known(name, key)) attrs[key] = value;
    else if (name === "start") return undefined;
  }
  let uri: Uri | undefined;
  try {
    uri = parseUri(attrs.uri ?? "");
  } catch (e) {
    if (!(e instanceof UriError) || e.code !== "unsupported" || name !== "ref") return undefined;
  }
  if (name === "start" && uri?.kind !== "agent") return undefined;
  return uri ? { name, attrs, uri } : { name, attrs };
}

const known = (name: RefName, key: string) =>
  (name === "start" ? (startKeys as readonly string[]) : (refKeys as readonly string[])).includes(
    key,
  );

const limit = (key: string) => (key === "uri" ? 512 : key === "cwd" ? 1024 : 256);

const entities: [string, string][] = [
  ["&amp;", "&"],
  ["&quot;", '"'],
  ["&lt;", "<"],
  ["&gt;", ">"],
  ["&#124;", "|"],
];

// control says whether c is a C0 or C1 control or DEL.
const control = (c: string) => {
  const n = c.charCodeAt(0);
  return n < 0x20 || n === 0x7f || (n >= 0x80 && n <= 0x9f);
};

// decode reads an encoded value, once, left to right.
function decode(v: string): string | undefined {
  let out = "";
  for (let i = 0; i < v.length; ) {
    const c = v[i]!;
    if (c === "&") {
      const e = entities.find(([name]) => v.startsWith(name, i));
      if (!e) return undefined;
      out += e[1];
      i += e[0].length;
      continue;
    }
    if (c === "<" || c === ">" || c === "|" || control(c)) return undefined;
    out += c;
    i++;
  }
  return out;
}

const escapes: Record<string, string> = {
  "&": "&amp;",
  '"': "&quot;",
  "<": "&lt;",
  ">": "&gt;",
  "|": "&#124;",
};
const escapeValue = (v: string) => v.replace(/[&"<>|]/g, (c) => escapes[c]!);

// oneLine makes s well-formed without controls, a run of them one space.
function oneLine(s: string): string {
  const words: string[] = [];
  let word = "";
  for (const ch of s) {
    const cp = ch.codePointAt(0)!;
    if (cp >= 0xd800 && cp <= 0xdfff) continue;
    if (control(ch)) {
      if (word) words.push(word);
      word = "";
    } else word += ch;
  }
  if (word) words.push(word);
  return words.join(" ").trim();
}

// shorten cuts s to at most n bytes at a character, marking the cut.
function shorten(s: string, n: number): string {
  if (bytes(s) <= n) return s;
  const room = n - bytes(ellipsis);
  let out = "";
  for (const ch of s) {
    if (bytes(out + ch) > room) break;
    out += ch;
  }
  return out.replace(/ +$/, "") + ellipsis;
}

// formatRef writes a tag in its canonical form: keys in order, empty values
// left out, descriptions made one line and shortened to fit. It is "" if
// the uri or an argument cannot be written whole.
export function formatRef(name: RefName, attrs: Readonly<Record<string, string | undefined>>) {
  let out = openers[name];
  for (const k of name === "start" ? startKeys : refKeys) {
    let v = attrs[k] ?? "";
    if (described.has(k)) v = shorten(oneLine(v), 256);
    else if (bytes(v) > limit(k) || !wellFormed(v) || [...v].some(control)) return "";
    if (v === "") {
      if (k === "uri") return "";
      continue;
    }
    out += ` ${k}="${escapeValue(v)}"`;
  }
  out += "/>";
  return bytes(out) > maxRefTag ? "" : out;
}

// refLabel is what a tag is called: a ref's title, project, node or agent,
// a start's model or agent, else its uri.
export function refLabel(t: RefTag): string {
  const a = t.attrs;
  if (t.name === "start") return a.model || t.uri?.agent || "";
  return a.title || a.project || a.node || a.agent || a.uri || "";
}

// refTitle is text with each tag replaced by its label.
export const refTitle = (text: string) => project(text, refLabel);

// refSearchable is text with each tag replaced by its label, project and
// node.
export const refSearchable = (text: string) =>
  project(text, (t) => {
    const words = [refLabel(t)];
    for (const k of ["project", "node"]) {
      const v = t.attrs[k];
      if (v && v !== words[0]) words.push(v);
    }
    return words.join(" ");
  });

function project(text: string, f: (t: RefTag) => string): string {
  if (!text.includes("<vandra-")) return text;
  return parseRefs(text)
    .map((p) => (p.tag ? f(p.tag) : p.source))
    .join("");
}
