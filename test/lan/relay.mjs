import assert from "node:assert/strict";
import { readFile, rename, rm, writeFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

// Pairs at home, keeps working through the Relay once away, and moves back
// to the direct path at home without the page showing a reconnect.
const [link] = process.argv.slice(2);
assert.ok(link, "missing invite link");
let browser;
let page;

async function reportFailure(error) {
  console.error(`relay: ${error.stack ?? error}`);
  if (page) {
    // biome-ignore lint/performance/useDomNodeTextContent: Rendered text keeps failure output readable.
    console.error(await page.locator("body").innerText({ timeout: 2_000 }).catch(String));
    await page.screenshot({ path: "/io/browser.png", timeout: 2_000 }).catch(() => {});
  }
}

const timeout = setTimeout(() => {
  void reportFailure(new Error("timed out after 240 seconds")).finally(() => process.exit(1));
}, 240_000);

async function report(name, value) {
  const path = `/io/browser.${name}`;
  await writeFile(`${path}.tmp`, value);
  await rename(`${path}.tmp`, path);
}

// waitFor reads the shell's word, one file per step.
async function waitFor(name, seconds = 60) {
  const deadline = Date.now() + seconds * 1000;
  const path = `/io/shell.${name}`;
  while (Date.now() < deadline) {
    try {
      const text = await readFile(path, "utf8");
      await rm(path);
      return text;
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    await delay(100);
  }
  throw new Error(`timed out waiting for the shell's ${name}`);
}

// On the new conversation page, the machine's mark ends with its round trip.
const status = (text) =>
  page
    .getByRole("status")
    .filter({ hasText: new RegExp(`^${text}( · \\d+ ms)?$`) })
    .first();

try {
  browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  context.setDefaultTimeout(15_000);
  page = await context.newPage();
  page.on("pageerror", (error) => console.error(`relay: page error: ${error.message}`));
  page.on("console", (message) => {
    if (message.type() === "error") console.error(`relay: console error: ${message.text()}`);
  });
  page.on("requestfailed", (request) => {
    const at = new URL(request.url());
    if (request.resourceType() === "script" || request.isNavigationRequest()) {
      console.error(
        `relay: failed ${request.resourceType()} ${at.origin}${at.pathname}: ${request.failure()?.errorText}`,
      );
    }
  });
  page.on("framenavigated", (frame) => {
    if (frame === page.mainFrame()) {
      const at = new URL(frame.url());
      console.log(
        `relay: document ${at.origin}${at.pathname}${at.hash.startsWith("#/networks/") ? " (pairing)" : at.hash}`,
      );
    }
  });
  await page.goto(link);
  const output = page.locator('[role=img][aria-label^="Pairing code"]');
  await output.waitFor();
  const code = (await output.textContent()).replace(/\s/g, "");
  assert.match(code, /^\d{6}$/);
  await report("code", code);
  assert.equal(await waitFor("answer", 30), "allow\n");
  await pastFirstLook(page, status("Connected"));
  console.log("relay: paired at home over the direct path");

  await report("home", "1");
  assert.equal(await waitFor("away"), "1\n");
  // Losing the direct path is noticed by keepalive; the race then turns to
  // the Relay the Node's record names.
  await status("Connected · relayed").waitFor({ timeout: 90_000 });
  await page.evaluate(() => {
    location.hash = "#/new";
  });
  await page
    .getByRole("textbox", { name: "Message the agent", exact: true })
    .fill("Away from home");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  await page.getByText("You said: Away from home", { exact: true }).waitFor({ timeout: 30_000 });
  console.log("relay: away from home, the agent answered through the Relay");

  // The connection mark belongs to the machine page, not its conversation.
  // Keep it visible while observing the move back to the direct path.
  await page.evaluate(() => {
    location.hash = "#/new";
  });
  await status("Connected · relayed").waitFor();

  // Keep only the first interruption. The mark can move when the page
  // disconnects, so watch the document across remounts.
  const handoff = await page.evaluateHandle(() => {
    let failure;
    const observer = new MutationObserver(() => {
      for (const el of document.querySelectorAll("[role=status]")) {
        if (/^(Reconnecting|Connecting|Closed)/.test(el.textContent)) {
          failure = el.textContent;
          observer.disconnect();
          break;
        }
      }
    });
    observer.observe(document.body, { subtree: true, childList: true, characterData: true });
    return () => {
      observer.disconnect();
      return failure;
    };
  });
  await report("away", "1");
  assert.equal(await waitFor("back"), "1\n");
  // Let the automatic path probe run even if the browser gets no
  // network event. Surface an interruption even when no probe succeeds.
  try {
    await status("Connected(?: · peer to peer)?").waitFor({ timeout: 60_000 });
  } finally {
    const failure = await handoff.evaluate((finish) => finish());
    assert.equal(failure, undefined, `lost the connection while moving back: ${failure}`);
  }
  await page.getByRole("textbox", { name: "Message the agent", exact: true }).fill("Back home");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  await page.getByText("You said: Back home", { exact: true }).waitFor({ timeout: 30_000 });
  console.log("relay: back home, moved to the direct path without showing a reconnect");
  await report("done", "1");
} catch (error) {
  await reportFailure(error);
  process.exitCode = 1;
} finally {
  await browser?.close();
  clearTimeout(timeout);
}
