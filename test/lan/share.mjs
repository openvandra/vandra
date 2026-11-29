import assert from "node:assert/strict";
import { readFile, rename, writeFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

const [sInvite, gInvite, hInvite] = process.argv.slice(2);
assert.ok(sInvite && gInvite && hInvite, "missing S, G and H invite links");
const sOrigin = new URL(sInvite).origin;
const gOrigin = new URL(gInvite).origin;
const hOrigin = new URL(hInvite).origin;
assert.notEqual(sOrigin, gOrigin);
assert.notEqual(sOrigin, hOrigin);
assert.notEqual(gOrigin, hOrigin);
const prompt = "A conversation shared between Networks";
const livePrompt = "A live update for the View guest";
const refused = "This guest message must be refused";
let browser;
const pages = new Map();
// The last events of each page, printed if the case fails.
const events = new Map();

async function reportFailure(error) {
  console.error(`share: ${error.stack ?? error}`);
  for (const [name, page] of pages) {
    console.error(`share: ${name}`);
    for (const line of events.get(name) ?? []) console.error(`share: ${name} ${line}`);
    // biome-ignore lint/performance/useDomNodeTextContent: Rendered text keeps failure output readable.
    console.error(await page.locator("body").innerText({ timeout: 2_000 }).catch(String));
    await page.screenshot({ path: `/io/${name}.png`, timeout: 2_000 }).catch(() => {});
  }
}

// Bound the whole case, including pairing, shell checks and browser shutdown.
const timeout = setTimeout(() => {
  void reportFailure(new Error("timed out after 300 seconds")).finally(() => process.exit(1));
}, 300_000);

async function report(name, value) {
  const path = `/io/browser.${name}`;
  await writeFile(`${path}.tmp`, value);
  await rename(`${path}.tmp`, path);
}

async function answer(name) {
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    try {
      return await readFile(`/io/shell.${name}`, "utf8");
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    await delay(100);
  }
  throw new Error(`timed out waiting for the shell's ${name}`);
}

async function newPage(context, name) {
  const page = await context.newPage();
  pages.set(name, page);
  page.on("pageerror", (error) => console.error(`share: ${name} page error: ${error.message}`));
  const log = [];
  events.set(name, log);
  const note = (line) => {
    log.push(`${new Date().toISOString().slice(11, 23)} ${line}`);
    if (log.length > 60) log.shift();
  };
  page.on("console", (m) => note(`console ${m.type()}: ${m.text().slice(0, 300)}`));
  page.on("websocket", (ws) => {
    note(`ws open ${ws.url()}`);
    ws.on("close", () => note(`ws close ${ws.url()}`));
  });
  return page;
}

const composer = (page) => page.getByRole("textbox", { name: "Message the agent", exact: true });
const navigation = (page) =>
  page.getByRole("navigation", { name: "Projects and conversations", exact: true });

async function pair(context, name, invite) {
  const page = await newPage(context, name);
  await page.goto(invite);
  const output = page.locator('[role=img][aria-label^="Pairing code"]');
  await output.waitFor();
  const code = (await output.textContent()).replace(/\s/g, "");
  assert.match(code, /^\d{6}$/);
  await report(`${name}.code`, code);
  assert.equal(await answer(`${name}.answer`), "allow\n");
  await pastFirstLook(page, navigation(page));
  assert.ok(!new URL(page.url()).hash.includes("secret="), "invite remains in URL");
  return page;
}

async function send(page, text) {
  await composer(page).fill(text);
  await page.getByRole("button", { name: "Send", exact: true }).click();
}

// openShare opens the conversation's share dialog from its menu, not the
// sidebar's More.
async function openShare(page) {
  await page
    .locator("[data-slot=dropdown-menu-trigger][aria-label=More]:not([data-sidebar]):visible")
    .first()
    .click();
  await page.getByRole("menuitem", { name: "Share", exact: true }).click();
}

async function makeShare(page, level) {
  await openShare(page);
  const dialog = page.getByRole("dialog", { name: /^Share “/ });
  await dialog.getByRole("button", { name: level, exact: true }).click();
  if (level === "Message") {
    assert.equal(
      await dialog.getByRole("switch", { name: "Review messages", exact: true }).isChecked(),
      true,
      "Message share must require review",
    );
  }
  await dialog.getByRole("button", { name: "Create link", exact: true }).click();
  const field = dialog.getByRole("textbox", { name: "Link", exact: true });
  await field.waitFor();
  const link = await field.inputValue();
  assert.equal(new URL(link).origin, sOrigin);
  assert.match(new URL(link).hash, /^#\/share\/.+/);
  await dialog.getByRole("button", { name: "Close", exact: true }).click();
  return link;
}

async function standalone(page) {
  await page.getByText("Network S shares", { exact: true }).waitFor();
  assert.equal(await navigation(page).count(), 0, "share card must be a standalone page");
}

async function openOnOwn(page, link) {
  await page.goto(link);
  await standalone(page);
  await page.getByRole("button", { name: "Use my Vandra", exact: true }).click();
  await page.getByRole("textbox", { name: "Your Vandra", exact: true }).fill(gOrigin);
  await page.getByRole("button", { name: "Open there", exact: true }).click();
  await page.waitForURL((url) => url.origin === gOrigin);
  await standalone(page);
  await page.getByRole("button", { name: "Open", exact: true }).click();
  await page.waitForURL(/#\/shared\/[0-9a-f]{32}$/);
  assert.equal(new URL(page.url()).origin, gOrigin);
}

// sharingView opens one of the sharing views from the sidebar. In the
// Sharing area its rail button folds the sidebar away, so it is pressed
// only while the view's link is not shown.
async function sharingView(page, name) {
  const view = page.getByRole("link", { name, exact: true });
  if (!(await view.isVisible())) {
    await page.getByRole("link", { name: "Sharing", exact: true }).click();
  }
  await view.click();
}

async function pasteShare(page, link) {
  await sharingView(page, "With me");
  await page.getByRole("textbox", { name: "Share link", exact: true }).fill(link);
  await page.getByRole("button", { name: "Open", exact: true }).click();
  await standalone(page);
  await page.getByRole("button", { name: "Open", exact: true }).click();
}

try {
  browser = await chromium.launch();
  const sContext = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  const gContext = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  const hContext = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  sContext.setDefaultTimeout(15_000);
  gContext.setDefaultTimeout(15_000);
  hContext.setDefaultTimeout(15_000);
  const s = await pair(sContext, "s", sInvite);
  const g = await pair(gContext, "g", gInvite);
  const h = await pair(hContext, "h", hInvite);

  await send(s, prompt);
  await s.waitForURL(/#\/(?:n\/[0-9a-f]{12}\/)?c\/[a-z2-7]{26}$/);
  const session = new URL(s.url()).hash.split("/").at(-1);
  const conversationUrl = s.url();
  await s.getByText(`You said: ${prompt}`, { exact: true }).waitFor();
  await s.getByRole("button", { name: "Copy reply", exact: true }).waitFor();
  const link = await makeShare(s, "View");
  console.log("share: 1. S created a View link after the fake reply");

  const guest = await newPage(gContext, "guest");
  await openOnOwn(guest, link);
  await guest
    .getByRole("region", { name: "Conversation" })
    .getByText(prompt, { exact: true })
    .waitFor();
  await guest.getByText(`You said: ${prompt}`, { exact: true }).waitFor();
  assert.equal(await composer(guest).count(), 0, "View guest has a composer");
  await report("session", session);
  await report("prompt", prompt);
  const share = new URL(guest.url()).hash.split("/").at(-1);
  await report("share", share);
  await report("viewed", "1");
  assert.equal(await answer("checked"), "allow\n");
  console.log(
    "share: 2. G opened on its own Vandra; View shows the conversation without a composer",
  );

  await pasteShare(g, link);
  await g.waitForURL((url) => url.origin === gOrigin && url.hash === `#/shared/${share}`);
  await g.getByText(`You said: ${prompt}`, { exact: true }).waitFor();
  await sharingView(g, "With me");
  const incoming = g.getByRole("main").locator('a[href^="#/shared/"]');
  await incoming.waitFor();
  assert.equal(await incoming.count(), 1, "same-Network retry created a second share");
  assert.equal(await incoming.getAttribute("href"), `#/shared/${share}`);

  await pasteShare(h, link);
  await h.getByText("Link already used, expired or revoked.", { exact: true }).waitFor();
  assert.equal(new URL(h.url()).origin, hOrigin);
  assert.ok(!new URL(h.url()).hash.startsWith("#/shared/"), "H redeemed G's used link");
  console.log("share: 3. With me reopened G's same share and refused the used link on H");

  await send(s, livePrompt);
  await guest.getByText(`You said: ${livePrompt}`, { exact: true }).waitFor();
  assert.equal(await composer(guest).count(), 0);
  console.log("share: 4. the View guest received the next reply live");

  await openShare(s);
  const dialog = s.getByRole("dialog", { name: /^Share “/ });
  await dialog.getByRole("heading", { name: "People with access", exact: true }).waitFor();
  await dialog.getByRole("button", { name: "Revoke", exact: true }).click();
  await guest.getByText("No longer shared", { exact: true }).waitFor({ timeout: 5_000 });
  await dialog.getByRole("button", { name: "Close", exact: true }).click();
  console.log("share: 5. revocation ended the open guest page within five seconds");

  const messageLink = await makeShare(s, "Message");
  const messageGuest = await newPage(gContext, "message-guest");
  await openOnOwn(messageGuest, messageLink);
  await messageGuest.getByText(`You said: ${livePrompt}`, { exact: true }).waitFor();
  await send(messageGuest, refused);
  await messageGuest.getByText("Waiting for Network S", { exact: true }).waitFor();
  await s.getByText("Message · Network G", { exact: true }).waitFor();
  await s.getByText(refused, { exact: true }).waitFor();
  assert.equal(await composer(s).count(), 0, "review card did not replace the composer");
  await s.getByRole("button", { name: "Refuse", exact: true }).click();
  await composer(s).waitFor();
  await messageGuest
    .getByText("Waiting for Network S", { exact: true })
    .waitFor({ state: "hidden" });
  await messageGuest.getByText(refused, { exact: true }).waitFor({ state: "hidden" });

  await sharingView(s, "Activity");
  await s.getByText("Review refused", { exact: true }).waitFor();
  await s.goto(conversationUrl);
  // A subsequent completed turn bounds the absence check after the refusal.
  const afterRefusal = "The owner continues after refusing the guest";
  await send(s, afterRefusal);
  await s.getByText(`You said: ${afterRefusal}`, { exact: true }).waitFor();
  await messageGuest.getByText(`You said: ${afterRefusal}`, { exact: true }).waitFor();
  for (const page of [s, messageGuest]) {
    assert.equal(await page.getByText(`You said: ${refused}`, { exact: true }).count(), 0);
  }
  await report("refused", refused);
  console.log("share: 6. Refuse cleared the waiting message, recorded refusal and did not run it");

  // A browser with no Vandra of its own opens the link anonymously on S.
  const anonymousLink = await makeShare(s, "Message");
  const anonContext = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  anonContext.setDefaultTimeout(15_000);
  const anon = await newPage(anonContext, "anonymous");
  await anon.goto(anonymousLink);
  await standalone(anon);
  await anon.getByRole("textbox", { name: "Your name", exact: true }).fill("Robin");
  await anon.getByRole("button", { name: "Open", exact: true }).click();
  await anon.waitForURL(/#\/shared\/[0-9a-f]{32}$/);
  assert.equal(new URL(anon.url()).origin, sOrigin);
  await anon.getByText(`You said: ${afterRefusal}`, { exact: true }).waitFor();
  const allowed = "An anonymous guest's message the owner allows";
  await send(anon, allowed);
  await s.getByText("Message · Robin", { exact: true }).waitFor();
  await s.getByText("Anonymous", { exact: true }).first().waitFor();
  await s.getByRole("button", { name: "Allow", exact: true }).click();
  await anon.getByText(`You said: ${allowed}`, { exact: true }).waitFor();
  await s.getByText(`You said: ${allowed}`, { exact: true }).waitFor();

  const late = await newPage(
    await browser.newContext({ viewport: { width: 1440, height: 1000 } }),
    "anonymous-late",
  );
  await late.goto(anonymousLink);
  await standalone(late);
  await late.getByRole("textbox", { name: "Your name", exact: true }).fill("Sam");
  await late.getByRole("button", { name: "Open", exact: true }).click();
  await late.getByText("Link already used, expired or revoked.", { exact: true }).waitFor();

  await openShare(s);
  const anonDialog = s.getByRole("dialog", { name: /^Share “/ });
  // The row whose name is Robin: the share's own line in People with access.
  const robin = anonDialog
    .getByText("Robin", { exact: true })
    .locator("xpath=ancestor::div[.//button][1]");
  await robin.getByText("Anonymous", { exact: true }).waitFor();
  await robin.getByRole("button", { name: "Revoke", exact: true }).click();
  await anon.getByText("No longer shared", { exact: true }).waitFor({ timeout: 5_000 });
  await anon.reload();
  await anon.getByText("No longer shared", { exact: true }).waitFor();
  console.log(
    "share: 7. an unpaired browser joined anonymously, its allowed message ran, the used link was refused and revocation ended it",
  );
} catch (error) {
  await reportFailure(error);
  process.exitCode = 1;
} finally {
  await browser?.close();
  clearTimeout(timeout);
}
