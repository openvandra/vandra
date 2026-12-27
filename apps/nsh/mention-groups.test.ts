import { expect, open, test } from "nsh/test";

test("an opened file submenu accepts results that arrive later", async () => {
  const app = await open("./MentionGroupsProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.type("id:message:editor", "@");
  await app.waitUntil(() => app.storage()["fixture-query"] === "");
  await app.press("Files");
  await app.waitUntil(() => app.storage()["fixture-path"] === '["vandra-list:files"]');
  await app.waitUntil(() => app.storage()["fixture-files-ready"] === "true");
  await app.press("app.ts");
  await app.press("id:message:submit");
  await app.waitUntil(() => !!app.storage()["fixture-mention"]);
  expect(app.storage()["fixture-mention"]).toContain("/example/app.ts");
});

test("returning from a submenu reports the root and forwards a typed query", async () => {
  const app = await open("./MentionGroupsProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.type("id:message:editor", "@");
  await app.press("Files");
  await app.waitUntil(() => app.storage()["fixture-path"] === '["vandra-list:files"]');
  await app.keyboard.press("Escape");
  await app.waitUntil(() => app.storage()["fixture-path"] === "[]");
  await app.keyboard.press("Escape");
  await app.waitUntil(() => app.storage()["fixture-query"] === "closed");
  await app.type("id:message:editor", " @app");
  await app.waitUntil(() => app.storage()["fixture-query"] === "app");
  await app.waitUntil(() => app.storage()["fixture-files-ready"] === "true");
  await app.press("app.ts");
  await app.press("id:message:submit");
  await app.waitUntil(() => !!app.storage()["fixture-mention"]);
  expect(app.storage()["fixture-mention"]).toContain("/example/app.ts");
});

test("a conversation submenu submits its conversation target", async () => {
  const app = await open("./MentionGroupsProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 760,
  });
  await app.type("id:message:editor", "@");
  await app.press("Conversations");
  await app.waitUntil(() => app.storage()["fixture-path"] === '["vandra-list:conversations"]');
  await app.press("Example conversation");
  await app.press("id:message:submit");
  await app.waitUntil(() => !!app.storage()["fixture-mention"]);
  expect(app.storage()["fixture-mention"]).toContain("example-session");
});
