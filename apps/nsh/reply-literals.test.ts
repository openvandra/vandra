import { expect, open, test } from "nsh/test";

const a = "fausukzmfuxc6mbrgiztinjwg4";
const b = "gbsukzmfuxc6mbrgiztinjwg4a";
const uri = `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${a}/sessions/${a}`;
const before = `<vandra-ref uri="${uri}" title="Before"/>`;

async function read(name: string) {
  const app = await open("./ReplyLiteralProbe.tsx", {
    platform: "macos",
    width: 1350,
    height: 980,
  });
  let visits = 0;
  const step = async (id: string) => {
    await app.press("id:" + id);
    await app.wait(100);
    return app.texts().join("\n");
  };
  const first = await step(name);
  return {
    app,
    first,
    next: () => step("next"),
    async finish(during?: string) {
      const final = await step("end");
      const reopened = await step("reload");
      expect(final === reopened).toBe(true);
      if (during !== undefined) expect(final === during).toBe(true);
      return final;
    },
    inert(...names: string[]) {
      for (const name of names) expect(app.count("label:" + name)).toBe(0);
    },
    async visit(label: string, target: string) {
      await app.press("label:" + label);
      expect(app.storage().visit).toBe(`${++visits}/${target}`);
    },
  };
}

test("two code blocks in one quote preserve all three parts at EOF", async () => {
  const { first, finish } = await read("quote");
  const text = await finish(first);
  expect(/first[\s\S]*middle[\s\S]*second/.test(text)).toBe(true);
});

test("the last list item's open fence keeps a new indented row literal", async () => {
  const { first, next, finish, inert, visit } = await read("list");
  expect(first).toContain("Before");
  const during = await next();
  expect(during).toContain('title="Example"/>');
  inert("Example");
  const end = await finish(during);
  expect(end).toContain("Before");
  inert("Example");
  await visit("Before", a);
});

for (const indent of ["spaces", "tabs"]) {
  test("all sixty references in indented list code stay literal with " + indent, async () => {
    const { first, finish, inert } = await read(indent);
    const title = "a".repeat(150);
    inert(title);
    const end = await finish(first);
    expect(end.split(`<vandra-ref uri="${uri}" title="${title}"/>`).length - 1).toBe(60);
    inert(title);
  }, 30000);
}

test("an incomplete title after an escaped backtick retains its words", async () => {
  const { first, finish, visit } = await read("escaped");
  expect(first).not.toContain("Switch");
  const end = await finish();
  expect(end).toContain("Switch");
  expect(end).toContain('<vandra-ref uri="');
  await visit("Before", a);
});

test("decoded image text cannot borrow a tag from outside its source", async () => {
  const { first, finish, visit } = await read("image");
  const end = await finish(first);
  expect(end).toContain("<x-inline0 i=0></x-inline0>");
  expect(end).not.toContain(uri);
  await visit("Before", a);
});

test("decoded markup and a genuine code example in one image stay distinct", async () => {
  const { first, finish, inert } = await read("mixed");
  const end = await finish(first);
  expect(end).toContain("<x-inline0 i=0></x-inline0>");
  expect(end.split(before)).toHaveLength(2);
  inert("Before");
});

test("the first append outside a quoted fence holds the unfinished tag", async () => {
  const { next, finish, visit } = await read("leave");
  const mid = await next();
  expect(mid).toContain("sample");
  expect(mid).not.toContain("<vandra-");
  const end = await finish(await next());
  expect(end).toContain("Half");
  expect(end).not.toContain(uri);
  await visit("Half", a);
});

for (const container of ["cite", "bullet"]) {
  test("inline triple backticks preserve the next footnote in a " + container, async () => {
    const { first, finish, inert } = await read(container);
    const end = await finish(first);
    expect(end).toContain('title="Sample"/>');
    expect(end).toContain("Details");
    expect(end).not.toContain("[^1]");
    inert("Sample");
  });
}

for (const name of ["check", "fence"]) {
  test("partial tags wait for a line break in " + name, async () => {
    const { next, finish, inert } = await read(name);
    expect(await next()).not.toContain("Half");
    const during = await next();
    expect(during).toContain('title="Half');
    inert("Half");
    const end = await finish(during);
    expect(end).toContain('title="Half');
    inert("Half");
  });
}

test("a rich fence at EOF preserves its original example", async () => {
  const { first, finish, inert } = await read("metadata");
  expect(await finish(first)).toContain(before);
  inert("Before");
});

test("an unfinished tag in multiline inline code keeps its characters", async () => {
  const { first, finish, inert } = await read("multiline");
  expect(first).not.toContain("cut");
  const end = await finish();
  expect(end).toContain("line1");
  expect(end).toContain('<vandra-ref uri="cut');
  expect(end).not.toContain("cut`");
  inert("cut");
});

test("only the first sixty-four tags in a block are active", async () => {
  const { first, finish, app, inert } = await read("quota");
  const end = await finish(first);
  expect(end.split("Before")).toHaveLength(64);
  expect(app.count("label:Allowed")).toBe(1);
  expect(end).toContain('title="Excess"/>');
  inert("Excess");
});

test("an oversized block keeps its words and leaves later blocks active", async () => {
  const { first, finish, app, inert, visit } = await read("size");
  const end = await finish(first);
  expect(end).toContain('title="Before"/>');
  expect(end).toContain('title="Excess"/>');
  expect(end.split(" word").length - 1).toBe(6600);
  inert("Before", "Excess");
  await app.scroll("id:long-body", 10000);
  await app.waitFor("label:After");
  await visit("After", b);
}, 30000);

test("references in notes from different paragraphs stay ordered and appear once", async () => {
  const { first, finish, visit } = await read("notes");
  const end = await finish(first);
  expect(end.split("Before")).toHaveLength(2);
  expect(end.split("After")).toHaveLength(2);
  expect(end.indexOf("Before") < end.indexOf("After")).toBe(true);
  await visit("Before", a);
  await visit("After", b);
});

test("a mounted reply displays all 320 streamed rows with one tag per row", async () => {
  const { app, finish, inert } = await read("measure");
  await app.waitUntil(() => !!app.storage().timing, { timeout: 180000 });
  const timing = JSON.parse(app.storage().timing!);
  console.log("LIVE_TABLE_MS", JSON.stringify(timing));
  expect(timing.frames.count).toBe(320);
  expect(timing.updates.count).toBe(320);
  const during = app.texts().join("\n");
  const end = await finish(during);
  for (let i = 0; i < 320; i++) {
    expect(end.includes(`row-${i}`)).toBe(true);
    expect(end.includes(`title="Link-${i}"/>`)).toBe(true);
  }
  inert("Link-0", "Link-63", "Link-319");
}, 210000);
