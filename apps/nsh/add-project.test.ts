import { expect, open, test } from "nsh/test";

for (const [name, shape] of [
  ["phone", { width: 390, height: 760 }],
  ["Mac", { platform: "macos", width: 1000, height: 760 }],
] as const) {
  test(`a project's folder is found by walking the Node's folders on a ${name}`, async () => {
    const app = await open("./AddProjectProbe.tsx", shape);
    await app.press("id:open-folders");
    await app.waitFor("id:add-project-folders");
    await app.waitFor("notes");
    expect(app.count(".kept")).toBe(0);
    await app.press("role:switch");
    await app.waitFor(".kept");
    await app.press("notes");
    // The Node refuses the first: the window stays, saying so.
    await app.press("role:button[Choose]");
    await app.waitFor("The Node refused it once.");
    await app.press("role:button[Choose]");
    await app.waitFor("id:add-project-folders", { state: "gone" });
    expect(app.storage().added).toBe("synthetic:/work/sample/notes synthetic:/work/sample/notes");
  });
}
