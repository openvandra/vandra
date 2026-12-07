import assert from "node:assert/strict";
import { readFile, rename, writeFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

const [link] = process.argv.slice(2);
assert.ok(link, "missing invite link");
const prompt = "Browser coverage reaches the forwarded Node";
let browser;
let page;

async function reportFailure(error) {
  console.error(`nodes: ${error.stack ?? error}`);
  if (page) {
    // biome-ignore lint/performance/useDomNodeTextContent: Rendered text keeps failure output readable.
    console.error(await page.locator("body").innerText({ timeout: 2_000 }).catch(String));
    await page.screenshot({ path: "/io/browser.png", timeout: 2_000 }).catch(() => {});
  }
}

// Bound the whole case, including browser startup and shutdown.
const timeout = setTimeout(() => {
  void reportFailure(new Error("timed out after 90 seconds")).finally(() => process.exit(1));
}, 90_000);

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

// waitUntil waits for check to hold, for 15 seconds at most.
async function waitUntil(check) {
  for (let tries = 0; tries < 150; tries++) {
    if (await check()) return;
    await delay(100);
  }
  throw new Error("waited too long");
}

async function deviceKey() {
  return page.evaluate(
    () =>
      new Promise((resolve, reject) => {
        const open = indexedDB.open("vandra-device");
        open.onerror = () => reject(open.error);
        open.onsuccess = () => {
          const db = open.result;
          const tx = db.transaction("device", "readonly");
          const request = tx.objectStore("device").get("self");
          tx.onabort = () => reject(tx.error);
          tx.oncomplete = () => {
            const key = request.result?.sealed?.publicKey ?? [];
            resolve(Array.from(key, (b) => b.toString(16).padStart(2, "0")).join(""));
            db.close();
          };
        };
      }),
  );
}

try {
  browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  context.setDefaultTimeout(15_000);
  page = await context.newPage();
  page.on("pageerror", (error) => console.error(`nodes: page error: ${error.message}`));
  await page.goto(link);
  const output = page.locator('[role=img][aria-label^="Pairing code"]');
  await output.waitFor();
  const code = (await output.textContent()).replace(/\s/g, "");
  assert.match(code, /^\d{6}$/);
  await report("code", code);
  assert.equal(await answer(), "allow\n");
  await pastFirstLook(page, page.locator("[data-slot=machine-page]"));
  assert.ok(!new URL(page.url()).hash.includes("secret="), "invite remains in URL");

  await page
    .getByRole("navigation", { name: "Areas" })
    .getByRole("link", { name: "Network", exact: true })
    .click();
  // The area's sidebar lists the Nodes, each with how it is reached: a
  // direct one as plainly connected, followed by its round trip once
  // measured.
  const nodeRow = (name) =>
    page.getByRole("link").filter({ has: page.getByText(name, { exact: true }) });
  for (const [name, path] of [
    ["node-a", "Connected"],
    ["node-b", "Connected"],
    ["node-c", "Connected · forwarded"],
  ]) {
    await nodeRow(name)
      .getByRole("status")
      .filter({ hasText: new RegExp(`^${path}( · \\d+ ms)?$`) })
      .waitFor();
  }
  const bKey = (await nodeRow("node-b").getAttribute("href")).split("/")[2];
  await nodeRow("node-c").click();
  // C's page is at C's key.
  await page.waitForURL(/#\/n\/[0-9a-f]{12}\/nodes$/);
  const cKey = new URL(page.url()).hash.split("/")[2];
  // The page follows the address: C's whole key, once C's page is shown.
  await page
    .locator("[data-slot=agent-app-page]")
    .getByText(new RegExp(`^${cKey}[0-9a-f]{52}$`))
    .waitFor();
  console.log("nodes: A and B connected directly; C connected through forwarding");

  const navigation = page.getByRole("navigation", { name: "Projects and conversations" });
  // C's own page starts a conversation there, in no project.
  await page.evaluate((key) => {
    location.hash = `#/n/${key}/new`;
  }, cKey);
  await pastFirstLook(
    page,
    page.locator("[data-slot=machine-page]").getByText("node-c", { exact: true }),
  );
  await page.getByText("Default · Sonnet", { exact: true }).waitFor();
  await page.getByRole("textbox", { name: "Message the agent", exact: true }).fill(prompt);
  await page.getByRole("button", { name: "Send", exact: true }).click();
  await page.waitForURL(new RegExp(`#/n/${cKey}/c/[a-z2-7]{26}$`));
  const session = new URL(page.url()).hash.split("/").at(-1);
  assert.match(session, /^[a-z2-7]{26}$/);
  await page.getByText(`You said: ${prompt}`, { exact: true }).waitFor();
  await page.getByRole("button", { name: "Copy reply", exact: true }).waitFor();
  const conversation = navigation.locator(`a[href="#/n/${cKey}/c/${session}"]`);
  await conversation.getByText(prompt, { exact: true }).waitFor();
  await conversation.getByLabel("Node: node-c", { exact: true }).waitFor();
  console.log("nodes: C replied and its labelled session appeared in the merged sidebar");

  // A copied conversation link opens in another tab of the same browser,
  // which reaches C as a second client with the same device key.
  const tab = await context.newPage();
  await tab.goto(`${new URL(page.url()).origin}/#/n/${cKey}/c/${session}`);
  await tab.getByText(`You said: ${prompt}`, { exact: true }).waitFor();
  await tab.getByRole("textbox", { name: "Message the agent", exact: true }).fill("From the link");
  await tab.getByRole("button", { name: "Send", exact: true }).click();
  await page.getByText("You said: From the link", { exact: true }).waitFor();
  await tab.close();
  console.log(
    "nodes: the conversation link opened in a second tab, and its turn reached the first",
  );

  // Edited, the second message takes the conversation back to before it,
  // through the agent, and goes again as written now.
  await page
    .locator("[data-slot=user-message]")
    .filter({ hasText: "From the link" })
    .getByRole("button", { name: "Edit from here", exact: true })
    .click();
  const box = page.getByRole("textbox", { name: "Message the agent", exact: true });
  await page.getByText("Editing your message").waitFor();
  assert.equal((await box.textContent())?.trim(), "From the link");
  await box.fill("Edited");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await page.getByText("You said: Edited", { exact: true }).waitFor();
  await page.getByText("You said: From the link", { exact: true }).waitFor({ state: "detached" });
  await page.getByText(`You said: ${prompt}`, { exact: true }).waitFor();
  console.log("nodes: an edited message took the conversation back and went again");
  // A draft left in the box stays while the conversation is away, and
  // after the page is opened again.
  await box.fill("Half written");
  const here = page.url();
  await page.evaluate((key) => {
    location.hash = `#/n/${key}/new`;
  }, cKey);
  await page.locator("[data-slot=machine-page]").getByText("node-c", { exact: true }).waitFor();
  await box.fill("New on C");
  // Both machine pages reuse the new-conversation view; their boxes must
  // restore their own drafts rather than copying one into the other.
  const machine = async (key, name) => {
    await page.evaluate((key) => {
      location.hash = `#/n/${key}/new`;
    }, key);
    await page.locator("[data-slot=machine-page]").getByText(name, { exact: true }).waitFor();
  };
  await machine(bKey, "node-b");
  assert.equal(await box.textContent(), "");
  await box.fill("New on B");
  await machine(cKey, "node-c");
  await box.getByText("New on C", { exact: true }).waitFor();
  await page.goto(here);
  await box.getByText("Half written", { exact: true }).waitFor();
  await page.reload();
  await box.getByText("Half written", { exact: true }).waitFor();
  await box.fill("");
  await machine(cKey, "node-c");
  await box.getByText("New on C", { exact: true }).waitFor();
  await page.reload();
  await box.getByText("New on C", { exact: true }).waitFor();
  await box.fill("");
  await machine(bKey, "node-b");
  await box.getByText("New on B", { exact: true }).waitFor();
  await box.fill("");
  await page.goto(here);
  console.log(
    "nodes: conversation and new-conversation drafts stayed separate and survived reload",
  );
  // The conversations in no project, newest first, are dragged into the
  // order the reader wants, and one pinned; both kept by C, so they stay
  // after a reload.
  await page.evaluate((key) => {
    location.hash = `#/n/${key}/new`;
  }, cKey);
  await page.getByRole("textbox", { name: "Message the agent", exact: true }).fill("Second");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  await page.getByText("You said: Second", { exact: true }).waitFor();
  const loose = navigation.locator("[data-slot=agent-app-conversations] [data-slot=conversation]");
  const looseOrder = async () =>
    (await loose.allTextContents()).map((text) => (text.includes("Second") ? "second" : "first"));
  assert.deepEqual(await looseOrder(), ["second", "first"]);
  const first = navigation.locator(`a[href="#/n/${cKey}/c/${session}"]`);
  // Space takes hold, the arrows move it once held, Space drops it.
  const dragged = navigation.locator("[data-slot=conversation][data-dragging]");
  const over = navigation.locator("[data-slot=conversation][data-over]:not([data-dragging])");
  await first.focus();
  await page.keyboard.press("Space");
  await dragged.waitFor();
  // dnd-kit hears the keys of a drag from the next task on.
  await delay(200);
  await page.keyboard.press("ArrowUp");
  await over.waitFor();
  await page.keyboard.press("Space");
  await dragged.waitFor({ state: "detached" });
  await waitUntil(async () => (await looseOrder()).join() === "first,second");
  await navigation.getByRole("button", { name: "More for Second", exact: true }).click();
  await page.getByRole("menuitem", { name: "Pin", exact: true }).click();
  const pinned = navigation.locator("[data-slot=agent-app-pinned]");
  await pinned.getByText("Second", { exact: true }).waitFor();
  await page.reload();
  await pinned.getByText("Second", { exact: true }).waitFor();
  assert.deepEqual(await looseOrder(), ["first"]);
  // Pinning belongs to the menu; once pinned, a row can be dragged only
  // among the pinned. New pins follow the list's initial order.
  const pinnedOrder = async () =>
    (await pinned.locator("[data-slot=conversation]").allTextContents()).map((text) =>
      text.includes("Second") ? "second" : "first",
    );
  await first
    .locator("..")
    .getByRole("button", { name: /^More for / })
    .click();
  await page.getByRole("menuitem", { name: "Pin", exact: true }).click();
  await waitUntil(async () => (await pinnedOrder()).join() === "second,first");
  await first.focus();
  await page.keyboard.press("Space");
  await dragged.waitFor();
  // dnd-kit hears the keys of a drag from the next task on.
  await delay(200);
  await page.keyboard.press("ArrowUp");
  await over.waitFor();
  await page.keyboard.press("Space");
  await dragged.waitFor({ state: "detached" });
  await waitUntil(async () => (await pinnedOrder()).join() === "first,second");
  await page.reload();
  await pinned.getByText("Second", { exact: true }).waitFor();
  assert.deepEqual(await pinnedOrder(), ["first", "second"]);
  console.log("nodes: conversations kept their dragged order and were pinned by the menu");
  // A click whose cursor wobbles still opens the conversation: one put
  // back where it was, or carried sideways, which rows never move.
  const wobbled = async (row, moves) => {
    const box = await row.boundingBox();
    const x = box.x + box.width / 2;
    const y = box.y + box.height / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    for (const [dx, dy] of moves) await page.mouse.move(x + dx, y + dy, { steps: 3 });
    await page.mouse.up();
  };
  const second = pinned.locator("a").filter({ hasText: "Second" });
  await wobbled(second, [
    [0, 12],
    [0, 0],
  ]);
  await waitUntil(() => !page.url().endsWith(session));
  await wobbled(first, [[14, 0]]);
  await page.waitForURL(new RegExp(`/c/${session}$`));
  assert.deepEqual(await pinnedOrder(), ["first", "second"]);
  console.log("nodes: a click that wobbled still opened its conversation");

  const key = await deviceKey();
  assert.match(key, /^[0-9a-f]{64}$/);
  await report("session", session);
  await report("prompt", prompt);
  // The shell verifies ownership before revoking this device on B.
  await report("key", key);
  await page.getByText("This device was removed.", { exact: true }).waitFor();
  await delay(1_000);
  await page.getByText("This device was removed.", { exact: true }).waitFor();
  console.log("nodes: revocation on B removed the browser from the Network");
} catch (error) {
  await reportFailure(error);
  process.exitCode = 1;
} finally {
  await browser?.close();
  clearTimeout(timeout);
}
