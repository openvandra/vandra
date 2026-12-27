import { expect, open, test } from "nsh/test";

async function readingList() {
  const app = await open("./SessionSwitchProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
    storage: { links: "yes" },
  });
  await app.waitUntil(() => app.storage().ready === "yes", { timeout: 15000 });
  await app.press("id:sidebar-row:links >> role:button >> nth=0");
  await app.waitFor("id:message:editor");
  await app.wait(350);
  console.log("Reading list", JSON.stringify(app.texts().slice(-40)));
  return app;
}

test("a reply opens local and remote conversations with the same id and restores cached content", async () => {
  const app = await readingList();
  const stats = () => JSON.parse(app.storage()["switch-stats"] ?? "{}");
  const origin = stats().nodeId;
  await app.waitFor("id:transcript >> text:Field notes");
  await app.press("id:probe-rename");
  await app.waitFor("id:transcript >> text:New field notes");
  await app.press("the map");
  await app.waitUntil(() => stats().firstId === "Field-u-0");
  expect(stats().nodeId).toBe(origin);
  await app.press("id:sidebar-row:links >> role:button >> nth=0");
  await app.press("the route");
  await app.waitUntil(() => stats().firstId === "Travel-u-0");
  expect(stats().nodeId).not.toBe(origin);
  await app.press("id:sidebar-row:links >> role:button >> nth=0");
  await app.press("id:probe-silent");
  await app.press("id:transcript >> text:Travel notes");
  await app.waitUntil(() => stats().firstId === "Travel-u-0");
}, 60000);

test("unavailable destinations leave the conversation and its draft in place", async () => {
  const app = await readingList();
  await app.type("id:message:editor", "Keep this draft");
  for (const label of ["Elsewhere", "Missing", "the map"]) {
    if (label === "the map") {
      await app.press("id:probe-disconnect");
      await app.waitUntil(() => !JSON.parse(app.storage()["switch-stats"] ?? "{}").connected);
    }
    await app.press(label);
    await app.waitFor("id:dismiss-link-error");
    await app.press("id:dismiss-link-error");
    expect(JSON.parse(app.storage()["switch-stats"] ?? "{}").selected).toBe("links");
    expect(app.value("id:message:editor")).toContain("Keep this draft");
  }
}, 60000);
