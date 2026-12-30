import { expect, open, test } from "nsh/test";

const capture = false;
const start = (scheme = "light", width = 940) =>
  open("./QueueSendersProbe.tsx", { platform: "macos", width, height: 700, storage: { scheme } });

async function shot(app: Awaited<ReturnType<typeof start>>, name: string) {
  if (!capture) return;
  await app.wait(400);
  await app.screenshot(`.nsh/queue-${name}.png`);
}

for (const scheme of capture ? ["light", "dark"] : ["light"]) {
  test(`session messages stay read-only among editable drafts in ${scheme}`, async () => {
    const app = await start(scheme);
    await app.waitFor("id:queue:1");
    await shot(app, scheme + "-folded");
    const words = app.accessibility("id:queue:1 >> label:Send now")?.description;
    await app.press("role:button[4 more]");
    await app.waitFor("id:queue:5");
    await shot(app, scheme + "-expanded");
    await app.press("role:button[Manage queue]");
    await app.waitFor("id:queue:manager:1");
    await shot(app, scheme + "-manager");
    expect(words).toContain("Release review");
    expect(words).toContain("请确认新版的搜索结果。");
    expect(app.texts().some((line) => line.includes("<vandra-message "))).toBe(false);
    for (const id of [1, 3, 4, 5])
      expect(app.count(`id:queue:manager:${id} >> label:Edit`)).toBe(0);
    expect(app.count("id:queue:manager:2 >> label:Edit")).toBe(1);
    await app.press("label:Select message 1");
    await app.keyboard.press("e");
    expect(app.count("id:queue:edit")).toBe(0);
    await app.press("label:Select message 2");
    await app.keyboard.press("e");
    await app.waitFor("id:queue:edit");
    expect(app.value("id:queue:edit")).toBe("Update @Guide");
    await app.keyboard.press("shift+1");
    await app.press("role:button[Save]");
    await app.waitUntil(() => !!app.storage().edited);
    expect(app.storage().edited).toBe("true");
  });
}

test("narrow queue summary includes the sender", async () => {
  const app = await start("light", 390);
  await app.waitFor("id:message:editor");
  await shot(app, "phone");
  expect(app.texts().some((line) => line.startsWith("Release review"))).toBe(true);
});

test("actions address original rows and leave the envelope untouched", async () => {
  const app = await start();
  await app.press("role:button[4 more]");
  await app.press("id:queue:3 >> label:Move to top");
  await app.waitUntil(() => app.storage().order === "3,1,2,4,5");
  await app.press("id:queue:3 >> label:Send now");
  await app.waitUntil(() => app.storage().action === "send:3:true");
  await app.press("id:queue:4 >> label:Remove");
  await app.waitUntil(() => app.storage().action === "remove:4:true");
});
