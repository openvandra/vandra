import { expect, open, test } from "nsh/test";

type App = Awaited<ReturnType<typeof open>>;
const windowSize = { platform: "macos" as const, width: 1100, height: 920 };
const shapes = ["arrow", "hand", "text", "forbidden", "resize", "zoom", "out", "grab", "other"];

async function cursor(app: App, target: string) {
  await app.hover(target);
  return sample(app);
}

async function sample(app: App) {
  const read = () => JSON.parse(app.storage()["cursor-sample"] ?? "[0,-1]");
  const start = read()[0];
  // Discard any sample in flight when MouseMoved was delivered.
  await app.waitUntil(() => read()[0] >= start + 2, { timeout: 3000 });
  return shapes[read()[1]];
}

test("inline actions take precedence over selectable prose in the window", async () => {
  const app = await open("./CursorProbe.tsx", windowSize);
  await app.waitFor("Wrapped");
  await app.wait(450);
  await app.waitUntil(() => !!app.storage()["sibling-draws"]);
  const paints = app.storage()["sibling-draws"];
  const errors: string[] = [];
  const check = async (target: string, expected: string) => {
    try {
      const shape = await cursor(app, target);
      console.log("cursor", target, shape, JSON.stringify(app.layout(target)));
      if (shape !== expected) errors.push(`${target}=${shape} expected ${expected}`);
    } catch (error) {
      errors.push(`${target} ${String(error)}`);
    }
  };
  for (const place of ["Middle", "Start", "End", "Wrapped", "Heading", "Table", "List"]) {
    await check(`text:${place}`, "hand");
    await check("text:Selectable prose", "text");
  }
  for (const id of ["action", "switch", "check"]) await check(`id:${id}`, "hand");
  for (const id of ["busy", "disabled", "blank"]) await check(`id:${id}`, "arrow");
  for (const label of ["Inert", "Explanation"]) await check(`text:${label}`, "arrow");
  await check("text:/Before /", "text");
  await check("id:markdown-table-copy", "hand");
  await check("label:Full screen", "hand");
  await check("label:Copy", "hand");
  await check("text:Linked", "hand");
  await check("text:Unlinked", "arrow");
  await check("id:blocked", "forbidden");
  // Hovers may repaint individual controls, but not the unrelated canvas.
  console.log("cursor sibling draws", paints, app.storage()["sibling-draws"]);
  expect(app.storage()["sibling-draws"]).toBe(paints);
  // Four points below the disclosure is empty space on desktop. On touch
  // this area belongs to the enlarged tap target.
  const disclosure = "role:button[Delegate: Notes]";
  const bounds = app.layout(disclosure)!;
  expect(Math.abs(app.layout("id:row-gap")!.y - bounds.y - bounds.height)).toBeLessThan(1);
  await check(disclosure, "hand");
  await check("id:row-gap", "arrow");
  await check("id:above", "hand");
  await app.scroll("id:scroll", 100);
  await app.wait(300);
  expect(await sample(app)).toBe("arrow");
  expect(app.layout("text:Wrapped")!.y).toBeGreaterThan(app.layout("id:wrapped")!.y + 10);
  await check("id:workspace-terminal", "arrow");
  await check("role:button[New terminal]", "hand");
  await app.press("role:button[New terminal]");
  await app.waitFor("role:button[Stop]");
  await check("id:workspace-terminal", "text");
  await check("role:button[Stop]", "hand");
  await check("id:menu", "hand");
  await app.press("id:menu");
  await app.waitFor("Choose");
  await check("text:Choose", "hand");
  await check("text:Unavailable", "arrow");
  expect(app.storage()["page-builds"]).toBe("1");
  expect(errors).toEqual([]);
}, 120000);

declare const galleryPages: string[];
const actions = [
  "button",
  "link",
  "checkbox",
  "switch",
  "radio",
  "menuitem",
  "menuitemcheckbox",
  "menuitemradio",
  "option",
  "tab",
  "combobox",
  "imagebutton",
  "keyboardkey",
  "treeitem",
];

// Classify from the accessible action and state, independently of styling.
// Only the center of an exposed control is a valid pointer target.
async function scan(app: App, page: string, parent = "") {
  let count = 0;
  const errors: string[] = [];
  type Box = NonNullable<ReturnType<App["layout"]>>;
  const controls: Box[] = [];
  for (const role of actions) {
    const selector = `${parent}role:${role}`;
    const n = app.count(selector);
    for (let i = 0; i < n; i++) {
      const target = `${selector} >> nth=${i}`;
      const rect = app.layout(target);
      if (!rect || rect.hidden || rect.clipped || !rect.height || !rect.width) continue;
      // The keyboard skip link is a transparent 1pt focus anchor. Its
      // separate visible action appears only on keyboard focus.
      if (rect.width <= 1 && rect.height <= 1 && app.viewStyle(target)?.effectiveOpacity === 0)
        continue;
      controls.push(rect);
      const info = app.accessibility(target);
      if (!info) throw new Error(`No action state for ${target}`);
      const active = !info.disabled && !info.busy;
      // Approach from a different shape. The surface caches the last shape
      // it set, even if AppKit has since restored the arrow in the window.
      if (parent) await app.hover(active ? "id:cursor-rest" : "id:gallery-width");
      const actual = await cursor(app, target);
      // Reorder grips are drag targets, even though they announce a button.
      const grip = role === "button" && /^Move (message|item|queued)/i.test(info.name);
      const ok = active
        ? grip
          ? actual === "grab"
          : ["hand", "zoom", "out"].includes(actual)
        : ["arrow", "forbidden"].includes(actual);
      const detail = [
        page,
        role,
        i,
        info.name.slice(0, 45),
        active,
        actual,
        Math.round(rect.x),
        Math.round(rect.y),
      ];
      console.log("target", JSON.stringify(detail));
      if (!ok) {
        console.log("cursor mismatch", JSON.stringify(detail));
        errors.push(JSON.stringify(detail));
      }
      count++;
    }
  }
  // Decorative icons inside buttons share the action. Standalone headers,
  // images and alerts must not claim it.
  let inert = 0;
  for (const role of ["header", "summary", "alert", "image", "columnheader"]) {
    const selector = `${parent}role:${role}`;
    const n = app.count(selector);
    for (let i = 0; i < n; i++) {
      const target = `${selector} >> nth=${i}`;
      const box = app.layout(target);
      if (!box || box.hidden || box.clipped || !box.width || !box.height) continue;
      const x = box.x + box.width / 2;
      const y = box.y + box.height / 2;
      if (controls.some((r) => x >= r.x && x <= r.x + r.width && y >= r.y && y <= r.y + r.height))
        continue;
      if (parent) await app.hover("id:gallery-width");
      const actual = await cursor(app, target);
      if (["hand", "zoom", "out"].includes(actual))
        errors.push(JSON.stringify([page, role, i, actual, app.accessibility(target)?.name]));
      inert++;
    }
  }
  console.log("coverage", page, count, inert);
  return { errors, count };
}

test("page actions and disabled controls use their native mouse cursors", async () => {
  const app = await open("./ViewGallery.tsx", windowSize);
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.setViewport(1440, 1000);
  await app.wait(450);
  expect(await cursor(app, "id:gallery-width")).toBe("hand");
  expect(await cursor(app, "id:cursor-rest")).toBe("arrow");
  const errors: string[] = [];
  let checked = 0;
  for (const page of galleryPages) {
    await app.press(`id:gallery-${page}`);
    await app.wait(180);
    const result = await scan(app, page, "id:cursor-surface >> ");
    checked += result.count;
    errors.push(...result.errors);
  }
  expect(checked).toBeGreaterThan(galleryPages.length);
  expect(errors).toEqual([]);
}, 480000);

test("conversation controls and the captured sidebar separator", async () => {
  const app = await open("./SessionSwitchProbe.tsx", { ...windowSize, storage: { links: "yes" } });
  await app.waitUntil(() => app.storage().ready === "yes", { timeout: 15000 });
  const row = "id:sidebar-row:links >> role:button >> nth=0";
  await app.waitFor(row);
  // Opening a real NSWindow and completing the first page transition can
  // reset AppKit's cursor independently of the fixture's data readiness.
  await app.wait(650);
  expect(await cursor(app, row)).toBe("hand");
  await app.press(row);
  await app.waitFor("id:message:editor");
  await app.wait(350);
  expect(await cursor(app, "id:message:editor")).toBe("text");
  const edge = "label:Sidebar width";
  expect(await cursor(app, edge)).toBe("resize");
  // macOS implements drag (native down, dragged events and up), but not
  // dragAndHold. Keep the window's samples from the entire long gesture.
  const x = app.layout(edge)!.x;
  const sequence = JSON.parse(app.storage()["cursor-sample"])[0];
  await app.drag(edge, { x: 600, y: 80 });
  await app.wait(180);
  const [last, , recent] = JSON.parse(app.storage()["cursor-sample"]);
  const path: string[] = recent.slice(sequence - last).map((id: number) => shapes[id]);
  console.log("cursor drag", x, app.layout(edge)!.x, JSON.stringify(path));
  expect(app.layout(edge)!.x).toBeGreaterThan(x);
  expect(app.layout(edge)!.x).toBeLessThan(x + 580);
  const release = path.findIndex((shape) => shape !== "resize");
  expect(release).toBeGreaterThan(3);
  expect(path.slice(release).includes("resize")).toBe(false);
  expect(await cursor(app, "id:message:editor")).toBe("text");
  const result = await scan(app, "workspace");
  expect(result.count).toBeGreaterThan(3);
  expect(result.errors).toEqual([]);
}, 120000);

test("the local browser chrome keeps the document's cursor separate", async () => {
  const app = await open("./BrowserClientProbe.tsx", windowSize);
  const browser = () => JSON.parse(app.storage()["browser-state"] || "{}");
  await app.waitUntil(() => browser().active === "draft:1");
  await app.waitFor("id:browser-address");
  await app.wait(650);
  const result = await scan(app, "browser-client");
  expect(result.count).toBeGreaterThan(0);
  expect(result.errors).toEqual([]);
}, 90000);

test("an openable attachment and its download control have different cursors", async () => {
  const app = await open("./SentImagesProbe.tsx", { ...windowSize, storage: { mode: "history" } });
  const photo = "id:attachment-image >> nth=0";
  await app.waitFor(photo);
  await app.wait(350);
  expect(await cursor(app, photo)).toBe("zoom");
  expect(await cursor(app, `role:button[Download sample-${"1234567890".repeat(6)}-0.png]`)).toBe(
    "hand",
  );
}, 90000);

test("guest actions follow availability", async () => {
  const app = await open("./GuestQueueProbe.tsx", windowSize);
  await app.waitFor("id:message:editor");
  await app.wait(450);
  const result = await scan(app, "guest-queue");
  await app.press("label:Edit >> nth=0");
  await app.waitUntil(() => app.storage().queue === "pending");
  expect(await cursor(app, "id:message:editor")).toBe("arrow");
  expect(await cursor(app, "label:Attach files")).toBe("arrow");
  expect(result.count).toBeGreaterThan(0);
  expect(result.errors).toEqual([]);
}, 90000);

test("a read-only guest has no actions on the title or unavailable editor", async () => {
  const app = await open("./CursorReadOnly.tsx", windowSize);
  await app.waitFor("Shared build");
  expect(app.count("id:message:editor")).toBe(0);
  expect(app.count("label:Attach files")).toBe(0);
  expect(await cursor(app, "text:Shared build >> nth=0")).toBe("arrow");
}, 30000);
