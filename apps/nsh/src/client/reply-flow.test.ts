import { TextView } from "nsh/base";
import { expect, test } from "nsh/test";
import { ReplyFlow } from "./reply-flow.ts";

const cases = [
  [
    "links defined later",
    'Intro\n\nSee [the guide][route].\n\nMiddle\n\n[route]: https://example.org\n    "Map"\n\nAgain [route].',
  ],
  [
    "footnotes",
    "Intro\n\nSee [^b] and [^a].\n\n[^a]: one\n\n    another line\n\n[^b]: two\n\nAgain [^a].",
  ],
  [
    "list continuations",
    "Intro\n\n1. one\n\n   more\n\n   - nested\n\n     continued\n\n2. two\n\nTail\n",
  ],
  [
    "nested fences",
    "Intro\n\n- item\n\n  ~~~~ts\n  ~~~\n\n  x\n  ~~~~\n\n> ```\n> y\n>\n> z\n> ```\n\nEnd",
  ],
  ["longer fence", "Intro\n\n````ts\nconst a = 4;\n\n```\n\nmore\n````\n\nDone"],
  ["HTML", "Intro\n\n<pre>\n\n# hidden\n\n</pre>\n\n<!-- x\n\ny -->\n\nTail"],
  ["setext", "Intro\n\nTwo lines\ncontinued\n===\n\nSmall\n-----\n\nTail"],
  ["a fence interrupts prose", "Example\n```ts\nconst x = 2;\n\nlet y;\n```\nTail"],
  [
    "tables and quotes",
    "Intro\n\n| Name | Count |\n| --- | ---: |\n| **Fruit** | 2 |\n\n> one\n>\n> two\nlazy\n\nTail",
  ],
  [
    "split markers",
    "🌱\n\n**bold** and _italics_ **中🌱**\n\n`code` and [link](https://example.org)\n\nTail",
  ],
] as const;

function compare(flow: ReplyFlow, source: string) {
  const pieces = flow.blocks.map((b) => b.raw);
  expect(pieces.join("")).toBe(source);
  const docs = flow.blocks.map((b) => b.document ?? TextView.parse(b.markdown));
  const whole = TextView.parse(source);
  expect(docs.flatMap((d) => d.blocks)).toEqual(whole.blocks);
  expect(docs.flatMap((d) => d.footnotes ?? [])).toEqual(whole.footnotes ?? []);
}

for (const [name, md] of cases) {
  test(`random UTF-16 cuts preserve the parsed document for ${name}`, () => {
    let seed = 73;
    for (const text of [md, md.replaceAll("\n", "\r\n")]) {
      for (let i = 0; i < 10; i++) {
        const flow = new ReplyFlow();
        for (let at = 0; at < text.length; ) {
          seed = (seed * 1664525 + 1013904223) >>> 0;
          const next = at + (i === 0 ? 1 : (seed % 17) + 1);
          flow.append(text.slice(at, next));
          at = next;
        }
        compare(flow, text);
      }
    }
  });
}

test("revisions preserve the frozen prefix and revisit only the changed tail", () => {
  const flow = new ReplyFlow();
  const base = "First **paragraph**.\n\n".repeat(500);
  flow.append(`${base}Part\n\nNext\n`);
  const first = flow.blocks.slice(0, 500);
  expect(first.length).toBe(500);
  for (let i = 0; i < 80; i++) flow.append("x");
  expect(flow.replace(`${base}Part\n\nChanged\n`)).toBeGreaterThan(499);
  expect(first.every((part, i) => flow.blocks[i] === part)).toBe(true);
  expect(flow.replace(`${base}Part\n\nChanged\n`)).toBe(flow.blocks.length);
  compare(flow, `${base}Part\n\nChanged\n`);
  flow.replace("New\n\nFresh");
  compare(flow, "New\n\nFresh");
  flow.replace("");
  expect(flow.blocks.length).toBe(0);
});

test("an open fence appends lines, ignores shorter markers and never consumes the next block", () => {
  const flow = new ReplyFlow();
  flow.append(`## Sample\n\n~~~~js\r\n${"let x = 1;\r\n".repeat(3000)}`);
  const lines = flow.blocks[1].code!.lines;
  expect(lines.length).toBe(3000);
  flow.append("~~~\n\nmore\r");
  flow.append("\n~~~~\n\n**After**");
  expect(flow.blocks[1].code!.lines === lines).toBe(true);
  expect(lines.slice(-3)).toEqual(["~~~", "", "more"]);
  expect(flow.blocks[2].raw).toBe("**After**");
});

test("a single long paragraph and table stay intact beside the frozen heading", () => {
  const flow = new ReplyFlow();
  flow.append(`## Sample\n\n**${"🌱".repeat(10000)}**\n\n`);
  flow.append(`| item |\n| --- |\n${"| pear |\n".repeat(2000)}`);
  expect(flow.blocks.length).toBe(3);
  expect(flow.blocks[1].raw.endsWith("**\n\n")).toBe(true);
  expect(flow.blocks[2].raw.split("pear").length).toBe(2001);
});

test("a reloaded prefix can enter and leave an open fence without duplicating lines", () => {
  const flow = new ReplyFlow();
  const prefix = "## Topic\n\nHere is an example.\n";
  flow.append(`${prefix}\`\`\`js\na`);
  const title = flow.blocks[0];
  flow.replace(`${prefix}\`\`\`js\na = 1;\n`);
  expect(flow.blocks[2].code!.lines).toEqual(["a = 1;"]);
  flow.replace(`${prefix}\`\`\`js\nb = 2;\n\`\`\`\nDone`);
  expect(flow.blocks[0] === title).toBe(true);
  expect(flow.blocks[2].code!.lines).toEqual(["b = 2;"]);
  compare(flow, `${prefix}\`\`\`js\nb = 2;\n\`\`\`\nDone`);
  flow.replace(`${prefix}Revised.`);
  compare(flow, `${prefix}Revised.`);
});

test("an unrelated definition cannot absorb code or the following linked paragraphs", () => {
  const flow = new ReplyFlow();
  flow.append(
    "See [manual](https://example.org) and `arr[0]`.\n\n- [x] done\n\n```ts\n" +
      "sample\n".repeat(1200) +
      "```\n\n",
  );
  const code = flow.blocks.find((b) => b.code);
  expect(!!code).toBe(true);
  flow.append("[note]: https://example.com\n\n");
  for (let i = 0; i < 150; i++) flow.append("Read [manual](https://example.org).\n\n");
  expect(flow.blocks.includes(code!)).toBe(true);
  expect(flow.blocks.length).toBeGreaterThan(150);
});
test("genuine late references leave the intervening fence mounted", () => {
  const flow = new ReplyFlow();
  const start = "See [this][ref] and [^note].\n\n```rs\nfn main() {}\n```\n\n";
  const tail = "[ref]: https://example.org\n\n[^note]: footer\n";
  flow.append(start);
  const code = flow.blocks.find((b) => b.code);
  flow.append(tail);
  expect(flow.blocks.includes(code!)).toBe(true);
  compare(flow, start + tail);
});
for (const prefix of ['<div class="note">', "<div/>", "    <!--", "    <?"]) {
  test(`a blank ends the HTML or indented line ${prefix}`, () => {
    const flow = new ReplyFlow();
    flow.append(`${prefix}\n\n# Visible\n\n~~~ts\nline\n~~~\n`);
    expect(flow.blocks.at(-1)?.code?.lines).toEqual(["line"]);
  });
}
test("replacing the high half of a scalar keeps active fence state", () => {
  const flow = new ReplyFlow();
  const start = "Intro\n\n```js\nlet x = ";
  flow.append(`${start}\ud83c`);
  flow.replace(`${start}12;\n\`\`\`\n\nDone`);
  expect(flow.blocks[1].code?.lines).toEqual(["let x = 12;"]);
  expect(flow.blocks[1].code?.closed).toBe(true);
  expect(flow.blocks[2].raw).toBe("Done");
});
