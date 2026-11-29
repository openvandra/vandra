import assert from "node:assert/strict";
import { readFile, writeFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";
import { chromium, devices, webkit } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

// A desktop browser pairs, starts a conversation and hands it to a phone,
// which lands in it as a temporary device; the link cannot be used twice,
// and a browser already paired opens the conversation without pairing.
const [link] = process.argv.slice(2);
assert.ok(link, "missing invite link");
const prompt = "Plan the handoff";
let chrome;
let safari;
const pages = [];

const timeout = setTimeout(() => {
  console.error("handoff: timed out after 90 seconds");
  process.exit(1);
}, 90_000);

async function answer() {
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    try {
      return await readFile("/io/handoff.answer", "utf8");
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    await delay(100);
  }
  throw new Error("timed out waiting for the pairing answer");
}

async function newPage(context, name) {
  const page = await context.newPage();
  page.on("pageerror", (error) => console.error(`handoff: ${name} page error: ${error.message}`));
  pages.push([name, page]);
  return page;
}

// handOff opens the conversation's handoff dialog and returns its link.
async function handOff(page) {
  await page.locator("header").getByRole("button", { name: "More", exact: true }).click();
  await page.getByRole("menuitem", { name: "Continue on phone", exact: true }).click();
  const anchor = page.getByRole("link", { name: "Link to this conversation", exact: true });
  const href = await anchor.getAttribute("href");
  assert.match(href, /#\/networks\/.*&open=[a-z2-7]{26}$/);
  return href;
}

try {
  chrome = await chromium.launch();
  safari = await webkit.launch();
  const desktop = await chrome.newContext({ viewport: { width: 1280, height: 800 } });
  desktop.setDefaultTimeout(15_000);
  const d = await newPage(desktop, "desktop");
  await d.goto(link);
  const output = d.locator('[role=img][aria-label^="Pairing code"]');
  await output.waitFor();
  await writeFile("/io/handoff.code", (await output.textContent()).replace(/\s/g, ""));
  assert.equal(await answer(), "allow\n");
  const composer = d.getByRole("textbox", { name: "Message the agent", exact: true });
  await pastFirstLook(d, composer);
  await composer.fill(prompt);
  await d.getByRole("button", { name: "Send", exact: true }).click();
  await d.waitForURL(/#\/(?:n\/[0-9a-f]{12}\/)?c\/[a-z2-7]{26}$/);
  const session = new URL(d.url()).hash.split("/").at(-1);
  await d.getByText(`You said: ${prompt}`, { exact: true }).waitFor();

  const handoff = await handOff(d);
  assert.ok(handoff.endsWith(`&open=${session}`), "the handoff names another conversation");
  const phoneContext = await safari.newContext(devices["iPhone 15"]);
  phoneContext.setDefaultTimeout(15_000);
  const phone = await newPage(phoneContext, "phone");
  await phone.addInitScript(() => {
    new MutationObserver(() => {
      if (document.querySelector('[role=img][aria-label^="Pairing code"]')) window.sawCode = true;
    }).observe(document, { childList: true, subtree: true });
  });
  await phone.goto(handoff);
  // The phone lands in the conversation, welcomed.
  await phone.getByText("On this phone", { exact: true }).waitFor();
  assert.ok(new URL(phone.url()).hash.endsWith(`/c/${session}`), "phone landed elsewhere");
  await phone.getByText(`You said: ${prompt}`, { exact: true }).waitFor();
  assert.equal(await phone.evaluate(() => window.sawCode ?? false), false, "phone showed a code");
  await phone.getByRole("button", { name: "Continue", exact: true }).click();
  // The desktop sees the phone come in, then closes the dialog itself.
  await d.getByRole("dialog").waitFor({ state: "detached" });
  console.log("handoff: the phone landed in the conversation as a temporary device");

  const late = await newPage(await safari.newContext(devices["iPhone 15"]), "late");
  await late.goto(handoff);
  await late.getByText(/^Pairing failed: /).waitFor();
  assert.equal(await late.getByText(`You said: ${prompt}`, { exact: true }).count(), 0);
  console.log("handoff: a used link lets no second phone in");

  await d.goto(link.replace(/#.*/, "#/devices/temporary"));
  // The paired desktop may keep the temporary phone.
  const row = d.getByRole("listitem").filter({ hasText: /\d+ h left/ });
  await row.getByRole("button", { name: "More", exact: true }).click();
  await d.getByRole("menuitem", { name: "Keep", exact: true }).waitFor();
  await d.keyboard.press("Escape");
  await d.goto(link.replace(/#.*/, `#/c/${session}`));
  const again = await handOff(d);
  await d.keyboard.press("Escape");
  const same = await newPage(desktop, "same");
  await same.goto(again);
  await same.getByText(`You said: ${prompt}`, { exact: true }).waitFor();
  assert.equal(await same.getByText("On this phone", { exact: true }).count(), 0);
  assert.equal(await same.locator('[role=img][aria-label^="Pairing code"]').count(), 0);
  console.log("handoff: a paired browser opens the conversation without pairing");
} catch (error) {
  console.error(`handoff: ${error.stack ?? error}`);
  for (const [name, page] of pages) {
    console.error(`--- ${name}`);
    // biome-ignore lint/performance/useDomNodeTextContent: Rendered text keeps failure output readable.
    console.error(await page.locator("body").innerText({ timeout: 2_000 }).catch(String));
    await page.screenshot({ path: `/io/handoff-${name}.png`, timeout: 2_000 }).catch(() => {});
  }
  process.exitCode = 1;
} finally {
  await chrome?.close();
  await safari?.close();
  clearTimeout(timeout);
}
