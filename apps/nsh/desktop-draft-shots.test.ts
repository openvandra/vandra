import { expect, open, test } from "nsh/test";

const editor = "id:message:editor";
const model = "id:message >> id:agent-model-picker";
const send = "role:button[Send]";
const project = "id:draft-project";
const checkout = "id:draft-checkout";
const path = "/laptop/a-long-project-name-for-a-small-window";
type App = Awaited<ReturnType<typeof open>>;

function options(app: App) {
  return app.count("id:message:tools") ? "id:message:tools" : "id:message:options";
}

async function longProject(app: App) {
  await app.keyboard.press("mod+n");
  await app.waitFor("id:agent-app-start");
  await app.type(editor, "Review the changes in this project.");
  await app.waitFor(send);
  await app.wait(300);
  if (app.count(options(app))) {
    await app.press(options(app));
    await app.press("role:button[Project: No project]");
  } else await app.press(project);
  await app.waitFor(path);
  await app.press(path);
  await app.waitUntil(() => app.storage().added === `laptop:${path}`);
  await app.waitFor("Reading this project's checkouts…", { state: "gone" });
  await app.wait(300);
}

for (const width of [1400, 900, 600]) {
  for (const colorScheme of ["light", "dark"] as const) {
    test(`desktop draft fits at ${width} in ${colorScheme}`, async () => {
      const app = await open("./DraftPlaceProbe.tsx", {
        platform: "macos",
        width,
        height: 840,
        colorScheme,
        storage: { "native-preferences": JSON.stringify({ theme: colorScheme }) },
      });
      await longProject(app);
      const folded = app.count(options(app)) > 0;
      if (width === 1400) expect(folded).toBe(false);
      if (width === 600) expect(folded).toBe(true);
      const frame = app.layout("id:message")!;
      const controls = folded
        ? [model, send, options(app)]
        : ["id:machine-picker", project, checkout, model, "role:button[Permissions]", send];
      let end = frame.x;
      for (const selector of controls) {
        const bounds = app.layout(selector)!;
        expect(bounds.width).toBeGreaterThan(0);
        expect(bounds.x >= end - 1).toBe(true);
        end = bounds.x + bounds.width;
      }
      expect(end <= frame.x + frame.width + 1 && end <= width + 1).toBe(true);
      const trigger = app.layout(model)!;
      const value = app.layout("id:message >> id:model-picker:trigger-value")!;
      expect(value.width).toBeGreaterThan(90);
      expect(value.x >= trigger.x).toBe(true);
      expect(value.x + value.width <= trigger.x + trigger.width + 1).toBe(true);
      try {
        await app.screenshot(`.nsh/desktop-draft-${width}-${colorScheme}.png`);
      } catch (error) {
        const failure = error as { code?: string; message?: string };
        const message = String(failure?.message ?? error);
        if (
          failure?.code !== "ERR_NSH_TEST_UNSUPPORTED" &&
          !message.includes("ERR_NSH_TEST_UNSUPPORTED") &&
          !message.includes("a screenshot needs a real platform")
        ) {
          throw error;
        }
      }
      if (folded) {
        await app.press(options(app));
        await app.press("role:button[Checkout: feature/open]");
        await app.waitFor("role:button[Save]");
      }
    });
  }
}

test("folded desktop selects open inside the window next to Options", async () => {
  const width = 600;
  const height = 840;
  const app = await open("./DraftPlaceProbe.tsx", { platform: "macos", width, height });
  await longProject(app);
  const button = options(app);
  await app.waitFor(button);
  const anchor = app.layout(button)!;
  const frame = app.layout("id:message")!;
  const select = async (title: string, item: string) => {
    await app.press(`role:button[${title}]`);
    await app.waitFor(item);
    await app.waitUntil(() => {
      const row = app.layout(item);
      if (!row || row.width <= 0 || row.height <= 0) return false;
      const right = row.x + row.width;
      const bottom = row.y + row.height;
      return (
        row.x >= 0 &&
        right <= width &&
        row.y >= 0 &&
        bottom <= height &&
        right >= anchor.x &&
        (bottom <= frame.y || row.y >= frame.y + frame.height)
      );
    });
    await app.press(item);
  };
  await app.press(button);
  await select("Permissions: Ask first", "role:option[Full access]");
  await app.press(button);
  await app.waitFor("role:button[Permissions: Full access]");
  await select("Machine: laptop", "role:option[server]");
  await app.waitUntil(() => app.storage().switched === "server");
  await app.waitFor("Changing the machine…", { state: "gone" });
  await app.waitUntil(() => app.enabled(send));
  await app.press(send);
  await app.waitUntil(() => !!app.storage().sent);
  expect(app.storage().created).toBe(JSON.stringify({ node: "server", path: "" }));
});
