import { expect, open, test } from "nsh/test";

const a = "fausukzmfuxc6mbrgiztinjwg4";
const b = "gbsukzmfuxc6mbrgiztinjwg4a";
const uri = `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${a}/sessions/${a}`;

async function reader() {
  const app = await open("./ReplyBoundaryProbe.tsx", {
    platform: "macos",
    width: 1350,
    height: 920,
  });
  const step = async (id: string) => {
    await app.press(`id:${id}`);
    await app.wait(80);
    return app.texts().join("\n");
  };
  const states = async (n: number, same = true) => {
    const during = await step(`sample-${n}`);
    const end = await step("end");
    const reopened = await step("reopen");
    expect(end === reopened).toBe(true);
    if (same) expect(during === end).toBe(true);
    return { during, end };
  };
  const inert = async (label: string) => {
    try {
      await app.press(`text:/${label}/`);
      throw new Error("Unexpected press");
    } catch (e) {
      expect(String(e)).toContain("no pressable view");
    }
  };
  // The text node measures the whole title, including the part clipped by
  // the mention. Aim inside the button, where the start of the label is.
  let visits = 0;
  const visit = async (title: string, target: string) => {
    const button = title.startsWith("<vandra-ref")
      ? `text:/${title.replace(/[.*+?^${}()|[\]\\]/g, "\\$&").replaceAll("/", "\\/")}/ >> role:button >> nth=0`
      : `label:${title}`;
    await app.waitFor(button);
    const box = app.layout(button)!;
    await app.press(button, { position: { x: Math.min(42, box.width / 2), y: box.height / 2 } });
    expect(app.storage().visit).toBe(`${++visits}/${target}`);
  };
  return { app, step, states, inert, visit };
}

test("stream repair cannot consume a complete title or following words", async () => {
  const { visit, states } = await reader();
  const titles = [
    "See [doc](https://example.com/long…",
    "Note [^1",
    "See ![pic",
    "Fix [bug",
    "Use `foo",
    "Try **bold",
  ];
  for (const [i, title] of titles.entries()) {
    const { during } = await states(i);
    expect(during).toContain(title);
    expect(during).toContain("done");
    expect(during).not.toContain("<vandra-");
    await visit(title, a);
  }
}, 30000);

test("HTML blocks retain original lines and never activate an inner tag", async () => {
  const { states, inert } = await reader();
  const { end } = await states(6);
  expect(end.split(`<vandra-ref uri="${uri}" title="First"/>`)).toHaveLength(4);
  expect(end).toContain("- item");
  expect(end).toContain("**bold**");
  await inert("First");
});

test("a following reference or lookalike preserves a literal manual link", async () => {
  const { states } = await reader();
  for (const i of [7, 8])
    expect((await states(i)).end).toContain("[Manual](https://example.org/original)");
});

test("incomplete attributes in headings and cells keep their words", async () => {
  const { states } = await reader();
  for (const i of [9, 10, 11, 21]) {
    const { during, end } = await states(i, i >= 11);
    if (i < 11) expect(during).not.toContain("Switch");
    expect(end).toContain("Switch");
    if (i === 11) {
      expect(end).toContain("code");
      expect(end).toContain("Other");
    }
    if (i === 21) expect(end).toContain('duplicate="x" duplicate="y"/>');
  }
}, 30000);

test("an accepted extension attribute keeps only the protocol destination", async () => {
  const { states, visit } = await reader();
  const { end } = await states(12);
  expect(end).toContain("[Open](vandra://");
  expect(end).not.toContain("-x=");
  await visit(`[Open](${uri.slice(0, -26) + b})`, a);
});

test("a still growing URI after a tag cannot open a session", async () => {
  const { app, step, inert } = await reader();
  const mid = await step("sample-13");
  expect(mid).toContain("First");
  expect(mid).not.toContain("Untitled conversation");
  expect(mid).not.toContain(b);
  await inert("Untitled conversation");
  const rejected = await step("sample-14");
  expect(rejected).toContain(`${b}#open=bad`);
  expect(await step("end")).toBe(rejected);
  expect(await step("reopen")).toBe(rejected);
  expect(app.storage().visit).toBeUndefined();
});

test("a long run cannot promote trailing visible prose to a definition", async () => {
  const { states } = await reader();
  const { end } = await states(15);
  expect(end.includes(`[keep]: /manual "${"x".repeat(7000)}"`)).toBe(true);
});

test("image code keeps its complete original element in alt text", async () => {
  const { states, inert } = await reader();
  expect((await states(16)).end).toContain('<vandra-ref uri="vandra://app" title="Example"/>');
  await inert("Example");
});

test("automatic, equal, blank and unnamed links follow renames without overriding explicit titles", async () => {
  const { states, step } = await reader();
  const { end } = await states(17);
  expect(end.split("Local name")).toHaveLength(5);
  expect(end).not.toContain(uri);
  const renamed = await step("rename");
  expect(renamed.split("New name")).toHaveLength(5);
  expect(renamed).toContain("Written");
  expect((await states(23)).end).toContain(uri);
});

test("ordinary Markdown keeps quoted words, escapes and following links", async () => {
  const { states, visit } = await reader();
  const { end } = await states(18);
  expect(end).toContain("Line 1 Line 2 & * ");
  expect(end).toContain("Switch");
  await visit("Untitled conversation", b);
});

test("a link can describe code or carry a title containing an opener", async () => {
  const { states, visit } = await reader();
  await states(19);
  await visit(`<vandra-ref uri="${uri}" title="First"/>`, b);
  await visit("Open", a);
});

test("a pending row stays hidden until it is final", async () => {
  const { states } = await reader();
  const { during, end } = await states(20, false);
  expect(during).toContain("present");
  expect(during).not.toContain("partial");
  expect(end).toContain("partial");
});

test("rows in a long table retain one heading and both reference labels", async () => {
  const { states } = await reader();
  const { end } = await states(22);
  expect(end.split("First")).toHaveLength(2);
  expect(end.split("Last")).toHaveLength(2);
  expect(end).toContain("row-63");
  expect(end).toContain("row-219");
});

test("a long compact list preserves its first reference and last item", async () => {
  const { app, states, visit } = await reader();
  const { end } = await states(24);
  expect(end.split("First")).toHaveLength(2);
  await visit("First", a);
  await app.scroll("id:list-body", 10000);
  await app.waitFor("text:step-219");
  expect(app.texts()).toContain("step-219");
}, 30000);
