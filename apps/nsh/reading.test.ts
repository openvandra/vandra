import { expect, open, test } from "nsh/test";

const desktop = { platform: "macos" as const, width: 960, height: 760 };
type App = Awaited<ReturnType<typeof open>>;
const list = "id:transcript";
const up = "role:button[Scroll to end]";

function sentence(app: App, prefix: string) {
  const box = app.layout(list)!;
  const line = app.texts().find((text) => {
    if (!text.startsWith(prefix)) return false;
    const y = app.layout(`text:${text}`)?.y ?? Number.NaN;
    return y > box.y + 20 && y < box.y + box.height - 30;
  });
  if (!line) throw new Error(`No visible ${prefix} in ${app.texts().slice(0, 12).join(", ")}`);
  const y = () => app.layout(`text:${line}`)?.y ?? Number.NaN;
  const before = y();
  return () => {
    expect(app.texts().filter((text) => text === line).length).toBe(1);
    expect(Math.abs(y() - before)).toBeLessThanOrEqual(4);
    expect(app.count(up)).toBe(1);
  };
}

for (const action of ["finish-earlier", "long-reset"]) {
  test(`a sentence inside a reply stays fixed after ${action}`, async () => {
    const app = await open("./ScrollStabilityProbe.tsx", desktop);
    await app.waitFor(list);
    await app.press("id:long");
    await app.waitUntil(() => JSON.parse(app.storage()["stability-log"] ?? "{}").earlierPending);
    await app.scroll(list, -7000);
    await app.waitFor("id:transcript:message:Visible");
    await app.wait(320);
    await app.scroll(list, 600);
    await app.wait(350);
    const check = sentence(app, "Visible sentence");
    await app.press(`id:${action}`);
    await app.wait(600);
    check();
  }, 60000);
}

for (const scenario of ["main-handoff", "guest-handoff"]) {
  test(`live text stays at its reading position during ${scenario}`, async () => {
    const app = await open("./HistoryFillProbe.tsx", { ...desktop, storage: { scenario } });
    await app.waitFor("id:transcript:message:reading-live");
    await app.wait(320);
    await app.scroll(list, -770);
    await app.waitFor(up);
    await app.wait(350);
    const check = sentence(app, "Answer sentence");
    await app.press("id:release-hold");
    await app.wait(360);
    check();
    await app.press("id:release-hold");
    await app.wait(540);
    check();
  });
}

test("a user scroll while waiting for live sync overrides the missing target", async () => {
  const app = await open("./ScrollStabilityProbe.tsx", desktop);
  await app.waitFor(list);
  await app.wait(250);
  await app.scroll(list, -900);
  await app.waitFor(up);
  await app.wait(240);
  await app.press("id:waiting");
  await app.waitFor("id:transcript:message:a-89");
  await app.wait(300);
  await app.scroll(list, -1050);
  await app.waitFor(up);
  await app.wait(300);
  const check = sentence(app, "Prompt ");
  await app.press("id:settled");
  await app.wait(400);
  check();
});

test("an immediate history completion respects the first upward motion", async () => {
  const app = await open("./ScrollStabilityProbe.tsx", desktop);
  await app.waitFor(list);
  await app.press("id:setup-midturn");
  await app.waitUntil(() => JSON.parse(app.storage()["stability-log"] ?? "{}").earlierPending);
  await app.wait(200);
  await app.scroll(list, -500);
  await app.press("id:finish-earlier");
  await app.wait(360);
  expect(app.count(up)).toBe(1);
});

for (const scenario of ["main-reconnect", "guest-reconnect", "main-growth", "guest-growth"]) {
  test(`the latest live text survives an empty live replay during ${scenario}`, async () => {
    const app = await open("./HistoryFillProbe.tsx", { ...desktop, storage: { scenario } });
    await app.waitFor("id:transcript:message:reading-live");
    const growing = scenario.endsWith("-growth");
    if (growing) {
      await app.press("id:release-hold");
      await app.waitFor("text:Answer sentence 67.");
    }
    await app.wait(300);
    await app.scroll(list, -770);
    await app.waitFor(up);
    await app.wait(300);
    const check = sentence(app, "Answer sentence");
    if (!growing) {
      await app.press("id:release-hold");
      await app.wait(200);
    }
    await app.press("id:release-hold");
    await app.wait(350);
    check();
    await app.press("id:release-hold");
    await app.wait(500);
    check();
  });
}

test("replaying a multi-file edit keeps the second file under the reader", async () => {
  const app = await open("./ScrollStabilityProbe.tsx", desktop);
  await app.waitFor(list);
  await app.press("id:files");
  await app.wait(350);
  await app.scroll(list, -4800);
  await app.waitFor("id:edit:run");
  await app.press("id:edit:run");
  await app.waitFor("id:edit:1");
  await app.press("id:edit:1");
  await app.wait(400);
  const y = () => app.layout("id:edit:1:part")?.y ?? Number.NaN;
  await app.scroll(list, y() - app.layout(list)!.y + 32);
  await app.wait(400);
  const before = y();
  const at = JSON.parse(app.storage()["stability-log"] ?? "{}").lastPos;
  expect(at.item?.id).toBe("edit:1");
  await app.press("id:replay-files");
  await app.wait(550);
  expect(Math.abs(y() - before)).toBeLessThanOrEqual(4);
  expect(app.count(up)).toBe(1);
  expect(at.itemId).toBe("edit");
}, 60000);

test("a folded file on return aligns to its original edit before the row", async () => {
  const app = await open("./ScrollStabilityProbe.tsx", desktop);
  await app.waitFor(list);
  await app.press("id:files");
  await app.wait(350);
  await app.scroll(list, -4800);
  await app.waitFor("id:edit:run");
  await app.wait(300);
  await app.press("id:cached-file");
  await app.wait(550);
  const y = app.layout("id:edit:part")?.y ?? Number.NaN;
  expect(Math.abs(y - app.layout(list)!.y)).toBeLessThanOrEqual(4);
  expect(app.count(up)).toBe(1);
});

test("Home at the start keeps the first sentence when earlier text fills the turn", async () => {
  const app = await open("./ScrollStabilityProbe.tsx", desktop);
  await app.waitFor(list);
  await app.press("id:long");
  await app.waitUntil(() => JSON.parse(app.storage()["stability-log"] ?? "{}").earlierPending);
  await app.scroll(list, -640);
  await app.waitFor(up);
  await app.press(up);
  await app.wait(280);
  await app.scroll(list, -7000);
  await app.waitFor("text:Visible sentence 0.");
  await app.wait(350);
  const y = () => app.layout("text:Visible sentence 0.")?.y ?? Number.NaN;
  const before = y();
  await app.keyboard.press("Home");
  await app.wait(320);
  await app.press("id:finish-earlier");
  await app.wait(550);
  expect(Math.abs(y() - before)).toBeLessThanOrEqual(4);
  expect(app.count(up)).toBe(1);
}, 60000);
