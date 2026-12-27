import { expect, open, test } from "nsh/test";

test("answer path invokes the supplied local-path action with the normalized path", async () => {
  const app = await open("./LocalPathProbe.tsx");
  await app.press("example.ts");
  await app.waitUntil(() => app.storage()["shown-path"] === "/code/app/example.ts");
  expect(app.storage()["shown-path"]).toBe("/code/app/example.ts");
});
