import assert from "node:assert/strict";
import { readFile, rename, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { extname, join, normalize } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

// Behind one NAT, with the Node behind another and only the Relay between
// them, opens the page the Relay names, served here from /web, pairs
// through the Relay and then reaches the Node peer to peer: each side
// learns its address beyond its NAT from the Relay's STUN.
const [link] = process.argv.slice(2);
assert.ok(link, "missing invite link");
let browser;
let page;

async function reportFailure(error) {
  console.error(`stun: ${error.stack ?? error}`);
  if (page) {
    // biome-ignore lint/performance/useDomNodeTextContent: Rendered text keeps failure output readable.
    console.error(await page.locator("body").innerText({ timeout: 2_000 }).catch(String));
  }
}

const timeout = setTimeout(() => {
  void reportFailure(new Error("timed out after 150 seconds")).finally(() => process.exit(1));
}, 150_000);

async function report(name, value) {
  const path = `/io/stun.${name}`;
  await writeFile(`${path}.tmp`, value);
  await rename(`${path}.tmp`, path);
}

async function waitFor(name, seconds) {
  const deadline = Date.now() + seconds * 1000;
  const path = `/io/shell.stun.${name}`;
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
  page = await context.newPage();
  await page.goto(link);
  const output = page.locator('[role=img][aria-label^="Pairing code"]');
  await output.waitFor({ timeout: 45_000 });
  const code = (await output.textContent()).replace(/\s/g, "");
  assert.match(code, /^\d{6}$/);
  await report("code", code);
  assert.equal(await waitFor("answer", 30), "allow\n");
  await pastFirstLook(
    page,
    page
      .getByRole("status")
      .filter({ hasText: /^Connected · (relayed|peer to peer)( · \d+ ms)?$/ })
      .first(),
  );
  console.log("stun: paired through the Relay from behind a NAT");
  await page
    .getByRole("status")
    .filter({ hasText: /^Connected · peer to peer( · \d+ ms)?$/ })
    .first()
    .waitFor({ timeout: 90_000 });
  console.log("stun: reached the Node behind the other NAT peer to peer");
  await report("done", "1");
} catch (error) {
  await reportFailure(error);
  process.exitCode = 1;
} finally {
  await browser?.close();
  server.close();
  clearTimeout(timeout);
}
