import { expect, open, test } from "nsh/test";

test("an expired plan leaves no header or stale time", async () => {
  const app = await open("./LimitHeaderProbe.tsx");
  await app.waitFor("id:full");
  expect(app.layout("id:spent")?.height ?? 0).toBe(0);
});
test("a full plan without a fraction retains its status", async () => {
  const app = await open("./LimitHeaderProbe.tsx");
  await app.waitFor("id:full");
  expect(app.texts().some((t) => t.includes("Weekly plan"))).toBe(true);
});
test("unknown usage follows the current language", async () => {
  const app = await open("./LimitHeaderProbe.tsx");
  await app.waitFor("id:full");
  expect(app.texts().includes("Usage unknown")).toBe(false);
});
