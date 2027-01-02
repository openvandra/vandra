import { formatInvite, formatRef } from "@vandra/app";
import { expect, test } from "nsh/test";
import { pendingRef, replyTags } from "./replyRefs.ts";

const uri =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4";
const title = 'Say "hi" & <b>a|b</b> &amp; [x](https://example.org)';
const ref = formatRef("ref", { uri, title });

test("bindings keep exact source, repeated cells and once-decoded plain labels", () => {
  const text = `🌱 | ${ref}${ref} | ${ref} |`;
  const tags = replyTags(text);
  expect(tags.map((t) => text.slice(t.start, t.end))).toEqual([ref, ref, ref]);
  expect(tags.every((t) => t.label === title && t.url === uri)).toBe(true);
  expect(replyTags(ref.repeat(65))).toHaveLength(64);
  expect(replyTags(`\uE000test:0\uE001 [spoof](vandra-ref:other/0)`)).toEqual([]);
  expect(replyTags(`<vandra-ref uri="${uri}" title="Bad &nbsp;"/>`)).toEqual([]);
});

test("non-session references and start tags stay in Markdown", () => {
  const invite = formatInvite({
    network: "a".repeat(52),
    id: "a".repeat(26),
    key: `${"b".repeat(51)}a`,
    secret: "a".repeat(52),
    at: "https://node.example.test",
  });
  const agent = uri.replace(/sessions\/.+/, "agents/claude");
  for (const target of [invite, agent, "vandra://app", `${uri}#open=bad`, "javascript:bad"]) {
    const source = formatRef("ref", { uri: target, title: "Test" });
    expect(replyTags(source)).toEqual([]);
  }
  const start = formatRef("start", { uri: agent, model: "Sample" });
  expect(replyTags(start)).toEqual([]);
});

test("each incomplete prefix waits until completion or newline in any context", () => {
  for (let n = 1; n < ref.length; n++) {
    const prefix = ref.slice(0, n);
    expect(pendingRef(ref + prefix)).toBe(prefix);
  }
  for (const text of ["a < b", "a <vandra-other", ref, "<vandra-r\n", "<vandra-start/>"])
    expect(pendingRef(text)).toBe("");
  const cut = "<vandra-r";
  for (const before of [
    "```mermaid\n",
    '```html title="demo"\n',
    "```html\n",
    "- ```html\n  ",
    "> ~~~\n> ",
    "    ",
    "Use `",
    "> ~~~\n> code\n",
    "```\nx\n```\n",
    "| a | ",
    "[^1]: ",
  ]) {
    expect(pendingRef(before + cut)).toBe(cut);
    expect(pendingRef(`${before + cut}\n`)).toBe("");
  }
  const long = `<vandra-ref title="${"a".repeat(5000)}`;
  expect(pendingRef(long)).toBe(long);
  expect(pendingRef(`${long}\r\n`)).toBe("");
});

test("the byte budget includes multibyte text and excludes the next block", () => {
  const exact = "🌱".repeat(8000) + " ".repeat(768 - new TextEncoder().encode(ref).length) + ref;
  expect(replyTags(exact)[0].url).toBe(uri);
  expect(replyTags(`${exact} `)).toEqual([]);
  expect(replyTags(ref)[0].url).toBe(uri);
});

test("oversized blocks with ten thousand candidates bypass substitution", () => {
  for (const run of [
    Array.from({ length: 10000 }, (_, i) => `<vandra-ref ${i + 1}/>`).join(""),
    "<vandra-ref ".repeat(10000),
    ref.repeat(10000),
  ]) {
    for (const prefix of ["", "Refs: ", "- "]) {
      expect(replyTags(prefix + run)).toEqual([]);
    }
  }
}, 30000);

test("only complete session references are passed to the renderer", () => {
  for (const prefix of [
    '<vandra-ref title="unfinished ',
    '`example <vandra-ref uri="cut` ends with /> ',
    `<vandra-ref uri="${uri}" title="${"x".repeat(4200)}"/>`,
    `<vandra-ref uri="${uri}" title="bad" title="twice"/>`,
  ]) {
    expect(replyTags(prefix + ref)).toEqual([
      { start: prefix.length, end: prefix.length + ref.length, label: title, url: uri },
    ]);
  }
});
