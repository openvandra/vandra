import { expect, open, test } from "nsh/test";

const editor = "id:message:editor";

test("a phone can choose the project directory before a silent listing answers", async () => {
  const app = await open("./PageInteractionsProbe.tsx", {
    platform: "ios",
    width: 466,
    height: 820,
  });
  await app.press("Draft");
  await app.type(editor, "unsent");
  await app.press("role:button[Use the project's own directory]");
  expect(await app.value(editor)).toBe("unsent");
});

test("scroll-to-end button shows waiting request summary and fits on iPhone viewport", async () => {
  const app = await open("./ScrollEndProbe.tsx", {
    platform: "ios",
    width: 390,
    height: 844,
  });
  await app.waitFor("id:transcript");
  await app.wait(250);

  await app.press("id:toggle-question");
  await app.scroll("id:transcript", -800);
  const name = "Scroll to end a question waits";
  await app.waitFor(`role:button[${name}]`);
  const button = app.layout(`role:button[${name}]`)!;
  const scroller = app.layout("id:transcript")!;
  const dock = app.layout("id:composer-dock")!;
  expect(button.x).toBeGreaterThanOrEqual(scroller.x);
  expect(button.x + button.width).toBeLessThanOrEqual(scroller.x + scroller.width + 1);
  expect(button.y + button.height).toBeLessThanOrEqual(dock.y + 1);
});
