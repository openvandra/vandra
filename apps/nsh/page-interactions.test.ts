import { expect, open, test } from "nsh/test";

const editor = "id:message:editor";
test("project typing and navigation work with a silent checkout query", async () => {
  const app = await open("./PageInteractionsProbe.tsx", {
    platform: "macos",
    width: 1050,
    height: 900,
  });
  await app.type(editor, "keep writing");
  expect(await app.value(editor)).toBe("keep writing");
  // A zero-height scroll area can still expose controls to headless tests.
  const page = app.layout("id:agent-app-page")!;
  const dock = app.layout("id:agent-app-dock")!;
  console.log("Project layout", JSON.stringify({ page, dock }));
  expect(page.height).toBeGreaterThan(0);
  expect(dock.y).toBeGreaterThan(page.y);
  await app.press("id:project-new-conversation");
  await app.waitUntil(() => app.count("id:project-search") === 0);
  await app.type(editor, "another draft");
  expect(await app.value(editor)).toBe("another draft");
});

test("an offline new draft is editable", async () => {
  const app = await open("./PageInteractionsProbe.tsx", {
    platform: "macos",
    width: 1050,
    height: 900,
  });
  await app.press("Draft");
  await app.press("Disconnect");
  await app.type(editor, "offline");
  expect(await app.value(editor)).toBe("offline");
});

test("a fast message match opens with a silent peer, an offline peer and a late old query", async () => {
  const app = await open("./PageInteractionsProbe.tsx", {
    platform: "macos",
    width: 1050,
    height: 900,
  });
  await app.press("Find");
  const input = "id:search-query";
  await app.type(input, "old");
  await app.waitUntil(() => app.storage().asked === "old");
  await app.keyboard.press("mod+a");
  await app.keyboard.press("backspace");
  await app.type(input, "fresh");
  await app.waitUntil(() => app.count("Read notes") > 0, { timeout: 1500 });
  expect(app.texts().includes("Away · Offline")).toBe(true);
  expect(app.texts().includes("Slow · Searching…")).toBe(true);
  await app.wait(1050);
  expect(await app.value(input)).toBe("fresh");
  expect(app.count("Earlier reply")).toBe(0);
  await app.press("Read notes");
  await app.waitUntil(() => app.storage().opened === "first");
});
