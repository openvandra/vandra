import { expect, open, test } from "nsh/test";

const capture = false;
const guide = () => open("./LiveDeltaProbe.tsx", { width: 920, height: 920 });
type Guide = Awaited<ReturnType<typeof guide>>;

function continuous(app: Guide) {
  for (const name of ["Previous", "Next", "Latest"])
    expect(app.count(`role:button[${name}]`)).toBe(0);
  expect(app.texts().some((s) => /^\d+ \/ \d+$/.test(s))).toBe(false);
}

async function formatted(app: Guide, title: string, place: string) {
  await app.waitUntil(() => app.texts().some((s) => s.includes(title)));
  await app.wait(260);
  console.log("Visible tail", JSON.stringify(app.texts().slice(-22)).slice(-900));
  continuous(app);
  expect(app.texts().includes(title)).toBe(true);
  expect(app.texts().includes(place)).toBe(true);
  expect(app.texts().some((s) => s.includes("northern route") && !s.includes("**"))).toBe(true);
  expect(app.texts().includes("Check the return time")).toBe(true);
  expect(app.texts().includes("const hours = distance / 3;")).toBe(true);
  expect(app.texts().includes("ts")).toBe(true);
  expect(app.texts().some((s) => s.includes("| Stop |") || s.includes("## "))).toBe(false);
}

test("a mounted reply keeps both sides of a split scalar and accepts replacement", async () => {
  const app = await guide();
  await app.waitFor("text:One");
  await app.press("id:add");
  await app.waitFor("text:One two");
  await app.press("id:grow");
  await app.waitUntil(() => app.texts().join("").includes("🌱end"));
  continuous(app);
  expect(app.texts().join("").includes("One twox")).toBe(true);
  await app.press("id:replace");
  await app.waitFor("text:Final");
  expect(app.texts().join("").includes("🌱end")).toBe(false);
});

test("long live answers retain headings, emphasis, lists, tables and code without a pager", async () => {
  const app = await guide();
  await app.waitFor("text:One");
  await app.press("id:notes");
  await formatted(app, "Field notes", "Meadow");
  if (capture) await app.screenshot(".nsh/half.png");
  await app.press("id:extend");
  await formatted(app, "Return journey", "Willow");
  const before = app.layout("text:Return journey")!;
  if (capture) await app.screenshot(".nsh/near.png");
  await app.press("id:finish");
  await formatted(app, "Return journey", "Willow");
  if (capture) await app.screenshot(".nsh/finished.png");
  const after = app.layout("text:Return journey")!;
  console.log("Following anchor", JSON.stringify({ before, after }));
  expect(Math.abs(after.y - before.y)).toBeLessThan(2);
  expect(app.texts().includes("Field notes")).toBe(true);
});

test("a whole replacement keeps its prefix and removes obsolete blocks", async () => {
  const app = await guide();
  await app.press("id:notes");
  await app.press("id:extend");
  await formatted(app, "Return journey", "Willow");
  await app.press("id:rewrite");
  await app.waitFor("text:New destination");
  await formatted(app, "Field notes", "Meadow");
  expect(app.texts().includes("Willow")).toBe(false);
});

test("finishing a long answer keeps the reader's scroll anchor", async () => {
  const app = await guide();
  await app.press("id:notes");
  await app.press("id:extend");
  await app.wait(400);
  continuous(app);
  await app.scroll("id:transcript", -650);
  await app.waitFor("role:button[Scroll to end]");
  await app.wait(300);
  const before = app.layout("text:Mile 21")!;
  await app.press("id:finish");
  await app.wait(400);
  const after = app.layout("text:Mile 21")!;
  console.log("Reader anchor", JSON.stringify({ before, after }));
  expect(Math.abs(after.y - before.y)).toBeLessThan(2);
  expect(app.shows("role:button[Scroll to end]")).toBe(true);
});

test("a multi-thousand-line open fence keeps line numbers through close", async () => {
  const app = await guide();
  await app.press("id:large");
  await app.waitUntil(() => app.texts().includes("2100"), { timeout: 45000 });
  continuous(app);
  expect(app.texts().includes("Example")).toBe(true);
  await app.press("id:line");
  await app.waitFor("text:Done");
  await app.waitUntil(() => app.texts().includes("2101"));
  expect(app.texts().join("").includes("const tail = 42;")).toBe(true);
  await app.press("id:finish");
  await app.wait(250);
  continuous(app);
  expect(app.texts().includes("2101")).toBe(true);
}, 70000);

test("long tables stay structured down to the last cell", async () => {
  const app = await guide();
  await app.press("id:table");
  await app.waitUntil(() => app.texts().includes("Harbor"), { timeout: 45000 });
  expect(app.texts().includes("City")).toBe(true);
  continuous(app);
  await app.press("id:finish");
  await app.wait(250);
  continuous(app);
  expect(app.texts().includes("Harbor")).toBe(true);
}, 70000);
