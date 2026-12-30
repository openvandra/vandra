import { expect, open, test } from "nsh/test";

async function maybeShot(app: Awaited<ReturnType<typeof open>>, name: string) {
  await app.wait(300);
  try {
    await app.screenshot(`.nsh/${name}.png`);
  } catch (error) {
    const failure = error as { code?: string; message?: string };
    const message = String(failure?.message ?? error);
    // Headless runs cannot draw a window, so screenshots are unsupported there.
    if (
      failure?.code !== "ERR_NSH_TEST_UNSUPPORTED" &&
      !message.includes("ERR_NSH_TEST_UNSUPPORTED") &&
      !message.includes("a screenshot needs a real platform")
    ) {
      throw error;
    }
  }
}

const sizes = [
  ["phone", 390, 844],
  ["desktop", 1000, 720],
] as const;

for (const [label, width, height] of sizes) {
  test(`capture long permission shots (${label})`, async () => {
    const app = await open("./PermissionScrollProbe.tsx", {
      platform: "macos",
      width,
      height,
      storage: { mode: "long-permission", scheme: "light" },
    });
    await app.waitFor("id:permission-request");
    await app.waitFor("id:answer-allow-once");
    await maybeShot(app, `perm-long-approve-${label}`);

    await app.scroll("id:permission-request:scroll", 4000);
    await app.waitUntil(() => {
      const last = app.layout("text:LAST_INPUT_LINE");
      const vp = app.layout("id:permission-request:scroll");
      return Boolean(last && vp && last.y + last.height <= vp.y + vp.height + 1);
    });
    await maybeShot(app, `perm-long-approve-${label}-bottom`);
    expect(
      app.layout("id:answer-allow-once")!.y + app.layout("id:answer-allow-once")!.height,
    ).toBeLessThanOrEqual(height + 1);
  });

  test(`capture short permission shot (${label})`, async () => {
    const app = await open("./PermissionScrollProbe.tsx", {
      platform: "macos",
      width,
      height,
      storage: { mode: "short-permission", scheme: "light" },
    });
    await app.waitFor("id:permission-request");
    await app.waitFor("id:answer-allow-once");
    await maybeShot(app, `perm-short-approve-${label}`);
    expect(app.layout("id:permission-request")!.height).toBeLessThan(420);
  });

  test(`capture long question shot (${label})`, async () => {
    const app = await open("./PermissionScrollProbe.tsx", {
      platform: "macos",
      width,
      height,
      storage: { mode: "long-question", scheme: "light" },
    });
    await app.waitFor("id:questions-request");
    await app.waitFor("role:button[Send answers]");
    await maybeShot(app, `perm-long-question-${label}`);
    expect(
      app.layout("role:button[Send answers]")!.y + app.layout("role:button[Send answers]")!.height,
    ).toBeLessThanOrEqual(height + 1);
  });
}
