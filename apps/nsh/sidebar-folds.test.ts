import { expect, open, test } from "nsh/test";

const capture = false;
const parent = "id:sidebar-row:lead";
const toggle = "id:sidebar-more:lead";
const title = "Transit guide for the autumn schedule";

async function start(scene: string, scheme: "light" | "dark", folds = "{}") {
  const app = await open("./SidebarFoldsProbe.tsx", {
    platform: "macos",
    width: 1024,
    height: 740,
    colorScheme: scheme,
    storage: { scene, scheme, folds },
  });
  await app.waitFor(toggle);
  return app;
}

for (const scheme of ["light", "dark"] as const) {
  test(`inline folds reveal one level and survive reopening in ${scheme}`, async () => {
    const app = await start("default", scheme);
    const before = app.layout(parent)!;
    expect(app.layout(toggle)!.y >= before.y).toBe(true);
    expect(app.count("role:button[11 more conversations]")).toBe(1);
    expect(app.count("id:sidebar-row:worker-2")).toBe(0);
    expect(app.count("id:sidebar-branch-rail:worker-1")).toBe(0);
    expect(app.layout("id:sidebar-branch:worker-1")!.x).toBe(
      app.layout("id:sidebar-branch-stem:lead")!.x,
    );
    expect(app.layout("id:sidebar-row:schedule")!.y - before.y).toBe(3 * before.height);
    if (capture) {
      await app.wait(450);
      await app.screenshot(`.nsh/mac-${scheme}-default.png`);
    }
    await app.press(toggle);
    await app.waitFor("id:sidebar-row:worker-2");
    expect(app.storage().selected ?? "").toBe("");
    expect(app.accessibility(toggle)?.expanded).toBe(true);
    expect(app.count("id:sidebar-more:worker-2")).toBe(1);
    expect(app.count("id:sidebar-row:task-2-0")).toBe(0);
    expect(app.count("id:sidebar-branch-rail:worker-1")).toBe(1);
    expect(app.layout(parent)!.y).toBe(before.y);
    if (capture) {
      await app.wait(450);
      await app.screenshot(`.nsh/mac-${scheme}-expanded.png`);
    }
    await app.waitUntil(() => !!app.storage().folds);
    const saved = app.storage().folds!;
    expect(JSON.parse(saved)["lead:more"]).toBe(true);
    const restored = await start("default", scheme, saved);
    await restored.waitFor("id:sidebar-row:worker-2");
    await restored.press(toggle);
    await restored.waitUntil(() => !restored.shows("id:sidebar-row:worker-2"));
    await restored.press("id:sidebar-title:lead");
    await restored.waitUntil(() => restored.storage().selected === "lead");
    expect(restored.accessibility(toggle)?.expanded).toBe(false);
  }, 60000);

  for (const scene of ["waiting", "narrow"]) {
    test(`deep urgency, title and controls fit in ${scene} mode in ${scheme}`, async () => {
      const app = await start(scene, scheme);
      await app.hover(parent);
      await app.wait(350);
      if (capture) await app.screenshot(`.nsh/mac-${scheme}-${scene}.png`);
      expect(app.count("role:button[11 more conversations]")).toBe(1);
      expect(app.count(`role:button[${title} A subconversation needs you]`)).toBe(1);
      const button = app.layout(toggle)!;
      const text = app.layout("id:sidebar-title:lead")!;
      const menu = app.layout(`role:button[More for ${title}]`)!;
      console.log("SIDEBAR_LAYOUT", scene, JSON.stringify({ text, button, menu }));
      expect(text.width).toBeGreaterThan(0);
      expect(text.x + text.width <= button.x).toBe(true);
      expect(button.x + button.width <= menu.x).toBe(true);
      expect(button.clipped).toBe(false);
      await app.press(`role:button[More for ${title}]`);
      await app.waitFor("text:Rename");
    }, 60000);
  }
}

test("Two unstarted children stay visible alongside a fold of stopped siblings", async () => {
  const app = await open("./SidebarFoldsProbe.tsx", {
    platform: "macos",
    width: 1024,
    height: 740,
    storage: { scene: "fresh" },
  });
  await app.waitFor("id:sidebar-more:fausukzmfuxc6mbrgiztinjwg4");
  expect(app.count("id:sidebar-row:one")).toBe(1);
  expect(app.count("id:sidebar-row:two")).toBe(1);
  expect(app.count("role:button[2 more conversations]")).toBe(1);
  expect(app.count("id:sidebar-row:done-a")).toBe(0);
});
