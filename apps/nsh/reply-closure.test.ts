import { expect, open, test } from "nsh/test";

const a = "fausukzmfuxc6mbrgiztinjwg4";
const b = "gbsukzmfuxc6mbrgiztinjwg4a";
const base = `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${a}/sessions/`;

async function show(name: string) {
  const app = await open("./ReplyLiteralProbe.tsx", {
    platform: "macos",
    width: 1350,
    height: 980,
  });
  await app.press("id:" + name);
  await app.wait(100);
  return app;
}

for (const [name, note] of [
  ["summaryContinuation", "Second line continues"],
  ["summaryInline", "Keep this explanation"],
]) {
  test(`a completed summary retains the footnote text "${note}"`, async () => {
    const app = await show(name);
    for (let visit = 1; visit <= 2; visit++) {
      await app.press("Show summary");
      await app.wait(100);
      const text = app.texts().join("\n");
      expect(text).toContain(note);
      expect(text.split(note)).toHaveLength(2);
      if (name === "summaryContinuation") expect(text).toContain("First line");
      await app.press("label:Before");
      expect(app.storage().visit).toBe(`${visit}/${a}`);
      await app.press("Hide summary");
    }
  });
}

for (const [name, expected] of [
  ["paired", `<vandra-ref uri="${base}${a}" title="Before"/> [View](${base}${b})`],
  ["altTitle", "<x-inline0 i=0></x-inline0>"],
]) {
  test(`${name} preserves the author's literal text without links`, async () => {
    const app = await show(name);
    const during = app.texts().join("\n");
    for (const step of ["", "end", "reload"]) {
      if (step) {
        await app.press("id:" + step);
        await app.wait(100);
      }
      const text = app.texts().join("\n");
      expect(text).toContain(expected);
      if (name === "paired") {
        expect(text).toContain('Example <vandra-ref uri="cut');
        expect(text).not.toContain("`");
      } else expect(text).not.toContain(base);
      expect(app.count("label:Before")).toBe(0);
      expect(app.count("label:View")).toBe(0);
      expect(text).toBe(during);
    }
  });
}

test("a lookalike without candidates skips tagged parsing", async () => {
  const app = await show("names");
  expect(app.storage().skipped).toBe("true");
});
