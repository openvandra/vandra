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
  await page.getByText("standalone-exit", { exact: true }).waitFor();
  await delay(2000);
  const state = process.env.SCREEN_ONLY ? "revoked" : "reachable";
  await page.screenshot({ path: `/shots/exits-${state}-desktop.png`, fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.screenshot({ path: `/shots/exits-${state}-mobile.png`, fullPage: true });
  console.log(`exit: captured ${state} list`);
} catch (error) {
  console.error(error);
  console.error(await page.locator("body").textContent().catch(String));
  await page.screenshot({ path: "/shots/exits-failure.png" }).catch(() => {});
  process.exitCode = 1;
} finally {
  await context.close();
}
