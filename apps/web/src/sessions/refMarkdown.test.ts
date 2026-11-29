import { expect, test } from "vitest";
import { maskRefs, refLink, refsByNonce, restoreTree } from "./refMarkdown.ts";

const uri = `vandra://networks/${"a".repeat(52)}/nodes/${"b".repeat(25)}a/sessions/${"c".repeat(25)}a`;
const tag = `<vandra-ref uri="${uri}" title="Fix a&#124;b"/>`;
const nonce = "n0nce";
const O = String.fromCharCode(0xe000);
const C = String.fromCharCode(0xe001);

test("masks tags, look-alikes and private-use characters so Markdown sees none", () => {
  const bad = `<vandra-ref uri="x" | y`;
  const m = maskRefs(`| ${tag} | ${tag} |\n${bad}\n${O}`, nonce, false);
  expect(m.text).not.toMatch(/<vandra-|\|.*\|.*\|.*\|/s);
  expect(m.text).toBe(`| ${O}n0nce:0${C} | ${O}n0nce:0${C} |\n${O}n0nce:1${C}\n${O}n0nce:2${C}`);
  expect(m.spans.map((s) => [s.source, Boolean(s.tag)])).toEqual([
    [tag, true],
    [bad, false],
    [O, false],
  ]);
  expect(maskRefs("plain text", nonce, false)).toEqual({ text: "plain text", spans: [] });
});

test("a tag past the 64th is literal even where it repeats a valid one", () => {
  const m = maskRefs(Array(65).fill(tag).join(" "), nonce, false);
  expect(m.spans.map((s) => Boolean(s.tag))).toEqual([true, false]);
});

test("while streaming, an end that could still become a tag waits", () => {
  expect(maskRefs("see <vandra-r", nonce, true).text).toBe("see ");
  expect(maskRefs(`see ${tag.slice(0, 40)}`, nonce, true).text).toBe("see ");
  expect(maskRefs("see <vandra-r", nonce, false).text).toBe("see <vandra-r");
  expect(maskRefs("a < b", nonce, true).text).toBe("a < b");
  expect(maskRefs("<vandra-ref uri\nnext", nonce, true).text).toBe(`${O}n0nce:0${C}\nnext`);
});

test("puts back what markers stand for: a chip's link in text, the source elsewhere", () => {
  const m = maskRefs(`${tag} <vandra-ref x`, nonce, false);
  const [chip, bad] = m.text.split(" ");
  const tree = {
    type: "root",
    children: [
      { type: "paragraph", children: [{ type: "text", value: `see ${chip} and ${bad}` }] },
      { type: "link", url: "https://x", children: [{ type: "text", value: `${chip}` }] },
      { type: "code", value: `${chip}`, lang: null, meta: null },
      { type: "html", value: `<b title="${chip}">` },
      // A marker of another text's nonce is no marker of this one.
      { type: "paragraph", children: [{ type: "text", value: `${O}other:0${C}` }] },
    ],
  };
  restoreTree(tree, m.spans, nonce);
  expect(tree.children).toEqual([
    {
      type: "paragraph",
      children: [
        { type: "text", value: "see " },
        {
          type: "link",
          url: "vandra-ref:n0nce/0",
          title: null,
          children: [{ type: "text", value: "Fix a|b" }],
        },
        { type: "text", value: " and <vandra-ref x" },
      ],
    },
    { type: "link", url: "https://x", children: [{ type: "text", value: "Fix a|b" }] },
    { type: "code", value: tag, lang: null, meta: null },
    {
      type: "html",
      value: `<b title="${tag.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;")}">`,
    },
    { type: "paragraph", children: [{ type: "text", value: `${O}other:0${C}` }] },
  ]);
});

test("a chip's link is read back only for the text that made it", () => {
  refsByNonce.set(nonce, maskRefs(tag, nonce, false));
  expect(refLink("vandra-ref:n0nce/0")?.source).toBe(tag);
  expect(refLink("vandra-ref:other/0")).toBe(undefined);
  expect(refLink("vandra-ref:n0nce/9")).toBe(undefined);
  refsByNonce.delete(nonce);
});
