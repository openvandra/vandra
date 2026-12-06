import assert from "node:assert/strict";
import { readFile, rename, writeFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

// Pairs with mac-a, bridges a new conversation of its Codex to linux-b's
// Claude Code, and prints the answer for the shell to check where it came
// from. The picker's screenshot on linux-b goes to /shots.
const [link] = process.argv.slice(2);
assert.ok(link, "missing invite link");
let browser;
let page;

async function reportFailure(error) {
  console.error(`bridge: ${error.stack ?? error}`);
  if (page) {
    // biome-ignore lint/performance/useDomNodeTextContent: Rendered text keeps failure output readable.
    console.error(await page.locator("body").innerText({ timeout: 2_000 }).catch(String));
    const names = await page
      .getByRole("button")
      .evaluateAll((all) => all.map((b) => b.getAttribute("aria-label")).filter(Boolean))
      .catch(String);
    console.error(`bridge: buttons ${JSON.stringify(names)}`);
    await page.screenshot({ path: "/shots/failure.png", timeout: 2_000 }).catch(() => {});
  }
}

const timeout = setTimeout(() => {
  void reportFailure(new Error("timed out after 140 seconds")).finally(() => process.exit(1));
}, 140_000);

async function report(name, value) {
  const path = `/io/browser.${name}`;
  await writeFile(`${path}.tmp`, value);
  await rename(`${path}.tmp`, path);
}

async function answer() {
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    try {
      return await readFile("/io/browser.answer", "utf8");
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    await delay(100);
  }
  throw new Error("timed out waiting for pairing approval");
}

try {
  browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  context.setDefaultTimeout(20_000);
  page = await context.newPage();
  page.on("pageerror", (error) => console.error(`bridge: page error: ${error.message}`));
  await page.goto(link);
  const output = page.locator('[role=img][aria-label^="Pairing code"]');
  await output.waitFor();
  const code = (await output.textContent()).replace(/\s/g, "");
  assert.match(code, /^\d{6}$/);
  await report("code", code);
  assert.equal(await answer(), "allow\n");
  await pastFirstLook(page, page.locator("[data-slot=machine-page]"));

  await page.getByRole("button", { name: /^Model: / }).click();
  await page
    .getByRole("group", { name: "Machines", exact: true })
    .getByRole("button", { name: /^linux-b/ })
    .click();
  // Another agent's section is folded to a row; the conversation's own
  // agent's, open.
  const section = page.locator("[data-slot=model-picker-section]", { hasText: "Claude Code" });
  await section.waitFor();
  if ((await section.getAttribute("aria-expanded")) === "false") await section.click();
  const tab = page.getByRole("tab", { name: /^Claude Code · /, exact: false }).first();
  await tab.click();
  await page.screenshot({ path: "/shots/bridge-page.png" });
  // The lender's own catalog, its default first: pick a model by name.
  await page
    .getByRole("tabpanel")
    .getByRole("option", { name: /^Opus 5\.5/ })
    .click();
  // linux-b's own sign-in is named by its account, here an API key.
  await page
    .getByRole("button", { name: "Model: linux-b · API key · Opus 5.5", exact: true })
    .waitFor();
  console.log("bridge: the conversation is bridged to linux-b's Claude Code");

  await page.getByRole("textbox", { name: "Message the agent", exact: true }).fill("say hello");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  const reply = page.getByText(/^hello from \w+ via [0-9.]+$/);
  await reply.waitFor({ timeout: 90_000 });
  console.log(`bridge: answered "${await reply.textContent()}"`);
} catch (error) {
  await reportFailure(error);
  process.exitCode = 1;
} finally {
  await browser?.close();
  clearTimeout(timeout);
}
