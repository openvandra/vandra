import { TextView } from "nsh/base";

// Offsets here are UTF-16. Only the decoder deals in wire byte offsets.
export type Fence = {
  marker: string;
  indent: number;
  language: string;
  lines: string[];
  closed: boolean;
};

function closes(line: string, marker: string) {
  const end = /^ {0,3}(`{3,}|~{3,})[ \t]*$/.exec(line);
  return !!end && end[1].startsWith(marker);
}

function literal(line: string, indent: number) {
  return line.slice(Math.min(indent, /^ */.exec(line)?.[0].length ?? 0));
}

export class ReplyBlock {
  // Avoid flattening a growing fence to display its last line. Retain the
  // original delimiters and line endings for whole-item reconciliation.
  #parts: string[] = [];
  pending = "";
  code?: Fence;
  length = 0;
  context = false;
  labels = new Set<string>();
  definitions = new Map<string, string>();
  suffix = "";
  document?: ReturnType<typeof TextView.parse>;
  get markdown() {
    return this.raw + this.suffix;
  }
  hasLabels = false;

  get raw() {
    return this.#parts.join("") + this.pending;
  }

  add(raw: string) {
    this.#parts.push(raw);
    this.length += raw.length;
  }

  partialCode() {
    const code = this.code;
    const line = this.pending.replace(/\r$/, "");
    if (!code || code.closed || !line || closes(line, code.marker)) return undefined;
    return literal(line, code.indent);
  }
}

const list = /^(?:[-+*]|\d{1,9}[.)])(?:\s|$)/;
const opener = /^( {0,3})(`{3,}|~{3,})(.*)$/;
function htmlEnd(line: string) {
  if (/^(?: {4}| *\t)/.test(line)) return;
  const s = line.trimStart();
  if (s.startsWith("<!--")) return "-->";
  if (s.startsWith("<![CDATA[")) return "]]>";
  if (s.startsWith("<?")) return "?>";
  // CommonMark type 1 alone uses a closing tag. Types 6 and 7 (including
  // div, details, and self-closing tags) end at the next blank line.
  const tag = /^<(pre|script|style|textarea)(?:\s|>|$)/i.exec(s);
  return tag ? "</" + tag[1].toLowerCase() + ">" : undefined;
}

const normalize = (label: string) => label.trim().replace(/\s+/g, " ").toLowerCase();

// A blank is only a candidate. Keep containers, indented continuations,
// underline headings, and table rows with the block that owns them. Nothing
// before the scan cursor is searched for line endings on the append path.
export class ReplyFlow {
  readonly blocks: ReplyBlock[] = [];
  #line = "";
  #blank = false;
  #fence?: string;
  #html: string[] = [];
  #high = "";
  #changed = 0;
  readonly refreshed = new Set<number>();
  #uses = new Map<string, Set<number>>();
  #defs = new Map<string, { owner: number; source: string }>();
  #notes = new Set<number>();

  // Only readers of a definition need to see it. Keep the original source
  // for replacement, and supply definitions to their own parser as a suffix.
  #index(i: number, block: ReplyBlock) {
    for (const [name, source] of block.definitions) {
      const old = this.#defs.get(name);
      if (old && old.owner < i) continue;
      if (old?.source === source) continue;
      this.#defs.set(name, { owner: i, source });
      for (const reader of this.#uses.get(name) ?? []) this.refreshed.add(reader);
    }
    for (const name of block.labels) {
      let uses = this.#uses.get(name);
      if (!uses) {
        uses = new Set();
        this.#uses.set(name, uses);
      }
      uses.add(i);
      if (name.startsWith("^")) this.#notes.add(i);
    }
  }

  #refresh(from: number) {
    let notes = false;
    for (let i = from; i < this.blocks.length; i++) {
      const block = this.blocks[i];
      if (block.code) continue;
      if (!block.hasLabels && !block.labels.size && !block.pending.includes("]")) continue;
      const raw = block.raw;
      block.definitions.clear();
      // Only the active block can have gained a definition or a completed
      // reference. A partial label may later turn into an inline link.
      for (const name of block.labels) this.#uses.get(name)?.delete(i);
      block.labels.clear();
      if (this.#notes.delete(i)) notes = true;
      for (const m of raw.matchAll(/^ {0,3}\[([^\]\n]+)\]:[ \t]*(.*)$/gm)) {
        const name = normalize(m[1]);
        const tail = raw.slice(m.index! + m[0].length);
        const continuation = name.startsWith("^")
          ? /^(?:\r?\n(?:[ \t]+[^\n]*|(?=\r?\n)))*/.exec(tail)
          : /^\r?\n[ \t]+(?:"[^"\n]*"|'[^'\n]*'|\([^\n]*\))/.exec(tail);
        if (!block.definitions.has(name))
          block.definitions.set(name, m[0] + (continuation?.[0] ?? ""));
      }
      for (const m of raw.matchAll(/\[([^\]\n]{1,999})\](?![:(])/g)) {
        block.labels.add(normalize(m[1]));
      }
      this.#index(i, block);
      if (block.labels.size || block.suffix || block.document) this.refreshed.add(i);
    }
    for (const i of this.refreshed) {
      const b = this.blocks[i];
      if (!b) continue;
      b.suffix = "";
      for (const name of b.labels) {
        const definition = this.#defs.get(name);
        if (definition && definition.owner !== i) b.suffix += "\n\n" + definition.source;
      }
      if (this.#notes.has(i)) notes = true;
      else b.document = undefined;
    }
    if (!notes) return;
    // Parse only the paragraphs which actually mention footnotes. Supplying
    // earlier labels as a small first paragraph preserves document numbering.
    const readers = [...this.#notes].sort((a, b) => a - b);
    const seen = new Set<string>();
    for (const i of readers) {
      const block = this.blocks[i];
      const prior = [...seen].map((name) => "[" + name + "]").join(" ");
      let source = block.markdown;
      for (const name of seen) {
        const def = this.#defs.get(name);
        if (def && !block.labels.has(name) && !block.definitions.has(name))
          source += "\n\n" + def.source;
      }
      const doc = TextView.parse(prior ? prior + "\n\n" + source : source);
      if (prior) doc.blocks.shift();
      for (const note of doc.footnotes ?? []) seen.add("^" + normalize(note.label));
      if (i !== readers.at(-1)) doc.footnotes = [];
      block.document = doc;
      this.refreshed.add(i);
    }
  }

  #accept(raw: string) {
    const line = raw.endsWith("\r\n") ? raw.slice(0, -2) : raw.slice(0, -1);
    const trimmed = line.trimStart();
    let block = this.blocks.at(-1);
    if (
      !block ||
      (this.#blank && trimmed && !(block.context && (trimmed !== line || list.test(trimmed))))
    ) {
      block = new ReplyBlock();
      this.blocks.push(block);
    }
    this.#blank = false;
    if (this.#fence) {
      if (closes(line, this.#fence)) {
        this.#fence = undefined;
        if (block.code) {
          block.code.closed = true;
          this.#blank = true;
        }
      } else if (block.code) {
        block.code.lines.push(literal(line, block.code.indent));
      }
      block.add(raw);
      return;
    }
    const end = htmlEnd(line);
    if (end && !this.#html.length) this.#html.push(end);
    if (this.#html.length) {
      block.add(raw);
      if (line.toLowerCase().includes(this.#html.at(-1)!)) this.#html.pop();
      return;
    }
    if (!trimmed) {
      block.add(raw);
      this.#blank = true;
      return;
    }
    const match = opener.exec(line);
    if (match && !(match[2][0] === "`" && match[3].includes("`"))) {
      // A top-level fence can interrupt a paragraph without a blank.
      // Keep indented list contents and reference definitions together.
      if (block.length && !block.context) {
        // A rewrite removing the opening fence can resume this paragraph.
        block.context = true;
        block = new ReplyBlock();
        this.blocks.push(block);
      }
      const [, spaces, marker, info] = match;
      this.#fence = marker;
      const language = info.trim();
      // Rich metadata, diagrams and nested fences stay with the Markdown
      // parser. A standalone code block can publish numbered lines directly.
      if (!block.length && !/\s/.test(language) && language !== "mermaid") {
        block.code = { marker, indent: spaces.length, language, lines: [], closed: false };
      }
      block.add(raw);
      return;
    }
    if (list.test(trimmed) || /^(?: {4}|\t)/.test(line) || /^\[\^/.test(trimmed))
      block.context = true;
    block.add(raw);
    if (line.includes("]")) block.hasLabels = true;
  }

  append(delta: string) {
    this.refreshed.clear();
    let data = this.#high + delta;
    this.#high = "";
    if ((data.charCodeAt(data.length - 1) & 0xfc00) === 0xd800) {
      this.#high = data.slice(-1);
      data = data.slice(0, -1);
    }
    const blocks = this.blocks;
    if (!data) return blocks.length;
    const last = blocks.at(-1);
    if (last) last.pending = "";
    this.#changed =
      last && (!this.#blank || this.#line || last.context) ? blocks.length - 1 : blocks.length;
    let at = 0;
    for (let next = data.indexOf("\n"); next !== -1; next = data.indexOf("\n", at)) {
      this.#accept(this.#line + data.slice(at, next + 1));
      this.#line = "";
      at = next + 1;
    }
    if (at < data.length) {
      this.#line += data.slice(at);
      if (!blocks.length || (this.#blank && !blocks.at(-1)?.context)) {
        blocks.push(new ReplyBlock());
        this.#blank = false;
      }
      const active = blocks[blocks.length - 1];
      active.pending = this.#line;
    }
    this.#refresh(this.#changed);
    return this.#changed;
  }

  replace(text: string) {
    let keep = 0,
      offset = 0;
    for (const block of this.blocks) {
      if (!text.startsWith(block.raw, offset)) break;
      offset += block.length + block.pending.length;
      keep++;
    }
    if (keep === this.blocks.length) {
      // The unpaired surrogate is outside the scanner state, including
      // an unfinished fence or line. Replace it without resetting either.
      this.#high = "";
      return this.append(text.slice(offset));
    }
    // The next line can decide whether the previous list continues.
    if (keep && this.blocks[keep - 1].context) {
      const before = this.blocks[--keep];
      offset -= before.length + before.pending.length;
    }
    this.blocks.length = keep;
    this.#line = this.#high = "";
    this.#blank = keep > 0;
    this.#fence = undefined;
    this.#html = [];
    this.#uses.clear();
    this.#defs.clear();
    this.#notes.clear();
    for (const [i, block] of this.blocks.entries()) this.#index(i, block);
    const from = Math.min(keep, this.append(text.slice(offset)));
    for (const readers of this.#uses.values()) for (const i of readers) this.refreshed.add(i);
    this.#refresh(this.blocks.length);
    return from;
  }
}
