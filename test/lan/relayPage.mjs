import assert from "node:assert/strict";
import { readFile, rename, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { extname, join, normalize } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { chromium, devices, webkit } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

// From a network where only the Relay is reachable, opens the page the
// Relay names, served here from /web as any static host would, with the
// Node's invite, pairs through the Relay and lists the Node's conversations.
// Its WebSockets to the Nodes fail, as Safari's do from an https page, so
// once at home it reaches B peer to peer.
const [link] = process.argv.slice(2);
assert.ok(link, "missing invite link");
let browser;
let phone;
let page;

async function reportFailure(error) {
  console.error(`relay page: ${error.stack ?? error}`);
  if (page) {
    // biome-ignore lint/performance/useDomNodeTextContent: Rendered text keeps failure output readable.
    console.error(await page.locator("body").innerText({ timeout: 2_000 }).catch(String));
    console.error(await page.evaluate(() => window.vandraPageState?.()).catch(String));
    await page.screenshot({ path: "/io/page.png", timeout: 2_000 }).catch(() => {});
  }
}

const timeout = setTimeout(() => {
  void reportFailure(new Error("timed out after 180 seconds")).finally(() => process.exit(1));
}, 180_000);

async function report(name, value) {
  const path = `/io/page.${name}`;
  await writeFile(`${path}.tmp`, value);
  await rename(`${path}.tmp`, path);
}

async function waitFor(name, seconds = 60) {
  const deadline = Date.now() + seconds * 1000;
  const path = `/io/shell.page.${name}`;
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

const types = {
  ".html": "text/html",
  ".js": "text/javascript",
  ".css": "text/css",
  ".svg": "image/svg+xml",
  ".json": "application/json",
  ".png": "image/png",
  ".webmanifest": "application/manifest+json",
  ".woff2": "font/woff2",
};
const server = createServer(async (req, res) => {
  const path =
    normalize(new URL(req.url, "http://page").pathname).replace(/^\/+/, "") || "index.html";
  try {
    const body = await readFile(join("/web", path));
    res.writeHead(200, { "content-type": types[extname(path)] ?? "application/octet-stream" });
    res.end(body);
  } catch {
    res.writeHead(404).end();
  }
});
await new Promise((resolve) => server.listen(8080, "127.0.0.1", resolve));

try {
  browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
  context.setDefaultTimeout(15_000);
  await context.routeWebSocket(/:7985\//, (ws) => ws.close());
  page = await context.newPage();
  page.on("pageerror", (error) => console.error(`relay page: page error: ${error.message}`));
  page.on("console", (message) => {
    if (message.type() === "error" || message.type() === "warning")
      console.error(`relay page: console ${message.type()}: ${message.text()}`);
  });
  await page.goto(link);
  assert.equal(new URL(page.url()).host, new URL(link).host, "page must come from the Relay");
  const output = page.locator('[role=img][aria-label^="Pairing code"]');
  await output.waitFor();
  const code = (await output.textContent()).replace(/\s/g, "");
  assert.match(code, /^\d{6}$/);
  await report("code", code);
  assert.equal(await waitFor("answer", 30), "allow\n");
  const relayed = page
    .getByRole("status")
    .filter({ hasText: /^Connected · relayed( · \d+ ms)?$/ })
    .first();
  await pastFirstLook(page, relayed);
  console.log("relay page: paired through the Relay on the page it names");
  const navigation = page.getByRole("navigation", { name: "Projects and conversations" });
  await navigation
    .locator('a[href*="/c/"]')
    .filter({ hasText: "Away from home" })
    .first()
    .waitFor({ timeout: 30_000 });
  console.log("relay page: listed the Node's conversations through the Relay");
  // B is at home and registers at no Relay: the page reaches it through A.
  await page
    .getByRole("navigation", { name: "Areas" })
    .getByRole("link", { name: "Network", exact: true })
    .click();
  await page
    .getByRole("link")
    .filter({ has: page.getByText("node-b", { exact: true }) })
    .getByRole("status")
    .filter({ hasText: /^Connected · forwarded( · \d+ ms)?$/ })
    .waitFor({ timeout: 30_000 });
  console.log("relay page: reached B, which has no Relay, forwarded through A");
  await report("home", "1");
  assert.equal(await waitFor("home"), "1\n");
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await page
    .getByRole("link")
    .filter({ has: page.getByText("node-b", { exact: true }) })
    .getByRole("status")
    .filter({ hasText: /^Connected · peer to peer( · \d+ ms)?$/ })
    .waitFor({ timeout: 45_000 });
  console.log("relay page: at home, reached B peer to peer");
  await page.goBack();
  // Hands the conversation to a phone that also reaches only the Relay.
  await navigation.locator('a[href*="/c/"]').filter({ hasText: "Away from home" }).first().click();
  await page.locator("header").getByRole("button", { name: "More", exact: true }).click();
  await page.getByRole("menuitem", { name: "Continue on phone", exact: true }).click();
  const handoff = await page
    .getByRole("link", { name: "Link to this conversation", exact: true })
    .getAttribute("href");
  assert.equal(new URL(handoff).host, new URL(link).host, "handoff must go through the Relay");
  phone = await webkit.launch();
  const phonePage = await (await phone.newContext(devices["iPhone 15"])).newPage();
  await phonePage.goto(handoff);
  await phonePage.getByText("On this phone", { exact: true }).waitFor({ timeout: 30_000 });
  await page.getByRole("dialog").waitFor({ state: "detached" });
  console.log("relay page: handed the conversation to a phone through the Relay");
  await report("done", "1");
} catch (error) {
  await reportFailure(error);
  process.exitCode = 1;
} finally {
  await browser?.close();
  await phone?.close();
  server.close();
  clearTimeout(timeout);
}
