import { expect, open, test } from "nsh/test";

const button = "role:button[Context: 110800 of 258400 tokens]";

test("the phone's Context row is pressed anywhere along it", async () => {
  const app = await open("./SessionProbe.tsx", { platform: "ios" });
  await app.press("label:Options");
  await app.waitFor(button);
  const row = app.layout("id:session-option-model")!;
  const context = app.layout(button)!;
  const value = app.layout("text:110.8K of 258.4K")!;
  // The row insets the button by 8 on each side.
  expect(context.width).toBeGreaterThan(row.width - 20);
  expect(value.x).toBeGreaterThan(context.x + context.width / 2);
  expect(value.x + value.width).toBeLessThan(context.x + context.width);
  await app.press(button);
  await app.waitUntil(() => app.count("text:Context") > 1);
});

test("the desktop's Context button holds its figure", async () => {
  const app = await open("./SessionProbe.tsx", { platform: "macos", width: 1100, height: 760 });
  await app.waitFor(button);
  const context = app.layout(button)!;
  const figure = app.layout("text:43%")!;
  expect(figure.x).toBeGreaterThan(context.x);
  expect(figure.x + figure.width).toBeLessThan(context.x + context.width);
});
