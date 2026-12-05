import { readFile, writeFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

const [link] = process.argv.slice(2);
const context = await chromium.launchPersistentContext("/io/exit-profile", {
  viewport: { width: 1440, height: 1000 },
});
const page = context.pages()[0];
page.setDefaultTimeout(30_000);
try {
  if (!process.env.SCREEN_ONLY) {
    await page.goto(link);
    const output = page.locator('[role=img][aria-label^="Pairing code"]');
    await output.waitFor();
    await writeFile("/io/browser.code", (await output.textContent()).replace(/\s/g, ""));
    const deadline = Date.now() + 30_000;
    while (Date.now() < deadline) {
      if (await readFile("/io/browser.answer", "utf8").catch(() => "")) break;
      await delay(100);
    }
    await pastFirstLook(page, page.locator("[data-slot=machine-page]"));
  }
  await page.goto(`${new URL(link).origin}/#/settings/exits`);
  await page.getByRole("heading", { name: "Exits", exact: true }).waitFor();
  // Named after the machine lending it, not the lender's label for us.
  await page.getByText("standalone-exit", { exact: true }).waitFor();
  await delay(2000);
  const state = process.env.SCREEN_ONLY ? "revoked" : "reachable";
  await page.screenshot({ path: `/shots/exits-${state}-desktop.png`, fullPage: true });
  await page.goto(`${new URL(link).origin}/#/devices`);
  await page.getByRole("button", { name: "standalone-exit" }).waitFor();
  await delay(2000);
  await page.screenshot({ path: `/shots/network-${state}-desktop.png`, fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`${new URL(link).origin}/#/settings/exits`);
  await page.getByRole("heading", { name: "Exits", exact: true }).waitFor();
  await delay(1000);
  await page.screenshot({ path: `/shots/exits-${state}-mobile.png`, fullPage: true });
  console.log(`exit: captured ${state} list`);
  if (!process.env.SCREEN_ONLY) {
    const origin = new URL(link).origin;
    const capture = async (name) => {
      await page.setViewportSize({ width: 1440, height: 1000 });
      await delay(500);
      await page.screenshot({ path: `/shots/${name}-desktop.png`, fullPage: true });
      await page.setViewportSize({ width: 390, height: 844 });
      await delay(500);
      await page.screenshot({ path: `/shots/${name}-mobile.png`, fullPage: true });
    };
    for (const off of [true, false]) {
      await page.setViewportSize({ width: 1440, height: 1000 });
      await page.goto(`${origin}/#/nodes`);
      const toggle = page.getByRole("switch", { name: "Exits", exact: true });
      await toggle.waitFor();
      await toggle.click();
      await page
        .locator(`[role=switch][aria-labelledby=exit-participation-label][aria-checked=${!off}]`)
        .waitFor();
      if (!off) {
        await page
          .getByRole("button", { name: "Let someone use this machine", exact: true })
          .click();
        const dialog = page.getByRole("dialog");
        await dialog.getByLabel("For", { exact: true }).fill("Synthetic borrower");
        await dialog.getByRole("checkbox").first().click();
        await dialog
          .getByRole("button", { name: "Let someone use this machine", exact: true })
          .click();
        await dialog.locator("#lending-offer").waitFor();
        await capture("exit-lending-offer");
        await page.keyboard.press("Escape");
      }
      await capture(`exit-machine-${off ? "off" : "on"}`);
      await page.setViewportSize({ width: 1440, height: 1000 });
      await page.goto(`${origin}/#/new/none`);
      await page.locator("[data-slot=model-picker]").click();
      await delay(1500);
      await capture(`exit-picker-${off ? "off" : "on"}`);
      await page.keyboard.press("Escape");
      if (off) {
        await page.goto(`${origin}/#/settings/exits`);
        await page.getByRole("heading", { name: "Exits", exact: true }).waitFor();
        await capture("exits-machine-off");
      }
    }
  }
} catch (error) {
  console.error(error);
  console.error(await page.locator("body").textContent().catch(String));
  await page.screenshot({ path: "/shots/exits-failure.png" }).catch(() => {});
  process.exitCode = 1;
} finally {
  await context.close();
}
