import { expect, open, test } from "nsh/test";

const a = "fausukzmfuxc6mbrgiztinjwg4";
const b = "gbsukzmfuxc6mbrgiztinjwg4a";
const base = `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${a}/sessions/`;
const ref = `<vandra-ref uri="${base}${a}" title="Before"/>`;

async function sample(name: string) {
  const app = await open("./ReplyLiteralProbe.tsx", {
    platform: "macos",
    width: 1350,
    height: 980,
  });
  let visits = 0;
  async function press(button: string) {
    await app.press(button);
    await app.wait(100);
    return app.texts().join("\n");
  }
  const during = await press("id:" + name);
  return {
    app,
    press,
    during,
    async finish() {
      const end = await press("id:end");
      expect(await press("id:reload")).toBe(end);
      return end;
    },
    async visit(label: string, target: string) {
      await app.press("label:" + label);
      expect(app.storage().visit).toBe(`${++visits}/${target}`);
    },
  };
}

for (const name of ["outside", "sameLine", "longCut", "afterFence"]) {
  test(`${name} leaves the next inline code example intact and inert`, async () => {
    const { app, during, finish } = await sample(name);
    const check = (text: string) => {
      expect(text).toContain('<vandra-ref uri="cut');
      expect(text).toContain(name === "sameLine" ? ref : `${ref} [View](${base}${b})`);
      if (name === "afterFence") {
        expect(text).toContain("const a = 1;");
        expect(text).toContain("const b = 2;");
      } else expect(text).toContain(name === "sameLine" ? "close with />" : "ends with />");
      if (name === "longCut") expect(text.split("w ").length - 1).toBe(2100);
      expect(app.count("label:Before")).toBe(0);
      expect(app.count("label:View")).toBe(0);
    };
    check(during);
    const end = await finish();
    check(end);
    expect(end).toBe(during);
  });
}

test("a separate reference after a fence and a broken example keeps its destination", async () => {
  const { during, finish, visit } = await sample("independent");
  expect(during).toContain('Example <vandra-ref uri="cut');
  await visit("Before", a);
  expect(await finish()).toBe(during);
  await visit("Before", a);
});

for (const name of [
  "listTail",
  "headingTail",
  "tableTail",
  "cellTail",
  "tildeTail",
  "htmlTail",
  "pictureTail",
]) {
  test(`${name} leaves the incomplete attribute to ordinary Markdown`, async () => {
    const { app, during, finish, visit } = await sample(name);
    if (name !== "tableTail" && name !== "cellTail") expect(during).not.toContain("Switch");
    const end = await finish();
    expect(end).toContain("<vandra-ref");
    expect(end).toContain("Switch");
    if (name === "pictureTail") {
      expect(end).toContain("Picture");
      expect(end).toContain('uri="cut');
    }
    const links = app.count("label:Switch");
    console.log("MARKDOWN_LINK", name, links);
    if (links) await visit("Switch", b);
    else expect(end).toContain(`[Switch](${base}${b})`);
  });
}

for (const name of ["codeAlt", "emphasisAlt"]) {
  test(`${name} keeps formatted image text independent of the title`, async () => {
    const { app, during, finish } = await sample(name);
    expect(during).toContain("<x-inline0 i=0></x-inline0>");
    expect(during).not.toContain(base);
    expect(await finish()).toBe(during);
    expect(app.count("label:Before")).toBe(0);
  });
}

test("a running summary hides a partial reference and activates it on completion", async () => {
  const { press, visit } = await sample("summaryLive");
  const first = await press("Show summary");
  expect(first).toContain("See");
  expect(first).not.toContain("<vandra-");
  expect(first).not.toContain("Hal");
  const complete = await press("id:next");
  expect(complete).toContain("Half");
  expect(complete).not.toContain(base);
  await visit("Half", a);
  expect(await press("id:end")).toContain("Half");
  await press("Hide summary");
  expect(await press("Show summary")).toContain("Half");
  await visit("Half", a);
});

test("a tagged fence shows its title without exposing the parser name", async () => {
  const { app, during, finish } = await sample("infoFence");
  expect(during).not.toContain("x-inline-");
  expect(during).toContain("Before");
  expect(during).toContain("example");
  expect(app.count("role:button[Before]")).toBe(0);
  expect(await finish()).toBe(during);
});

test("ending a summary releases an unfinished tail once and keeps it on reopen", async () => {
  const { press } = await sample("summaryLive");
  const first = await press("Show summary");
  expect(first).toContain("See");
  expect(first).not.toContain("<vandra-");
  expect(first).not.toContain("Hal");
  const end = await press("id:end");
  expect(end.split('<vandra-ref uri="')).toHaveLength(2);
  expect(end.split('title="Hal')).toHaveLength(2);
  await press("Hide summary");
  expect(await press("Show summary")).toBe(end);
});
