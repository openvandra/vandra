import assert from "node:assert/strict";
import { lookup } from "node:dns/promises";
import { readFile, writeFile } from "node:fs/promises";
import { extname, join, normalize } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { chromium, webkit } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

// The official web app, opened unpaired on the computer whose Node listens
// at 127.0.0.1:7878: where the browser already lets it reach the computer,
// it lists "This computer" at once and knocks; where the browser would ask
// first, it looks only when the person asks; where it may not, it offers
// only its one field to pair by.
// The app's address is served from /web, as its static host serves it.
const [name] = process.argv.slice(2);
assert.ok(
  [
    "chromium",
    "chromium-lan",
    "chromium-relay",
    "chromium-refused",
    "chromium-unallowed",
    "chromium-denied",
    "webkit",
  ].includes(name),
  `unknown case: ${name}`,
);
// The refused case opens the same page elsewhere, where relays do not let
// it look Nodes up.
const app =
  name === "chromium-refused" ? "https://elsewhere.vandra.test" : "https://app.vandra.live";
const relay = "relay.test:8443";
const types = {
  ".html": "text/html",
  ".js": "text/javascript",
  ".css": "text/css",
  ".svg": "image/svg+xml",
};
let browser;

// deskAddress is the other Node's IP address on the local network.
const deskAddress = async () => (await lookup("desk", { family: 4 })).address;

const timeout = setTimeout(() => {
  console.error(`${name}: timed out after 75 seconds`);
  process.exit(1);
}, 75_000);

async function answer() {
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    try {
      return await readFile(`/io/${name}.answer`, "utf8");
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    await delay(100);
  }
  throw new Error("timed out waiting for the answer");
}

try {
  browser = await (name === "webkit" ? webkit : chromium).launch();
  // The relay's certificate is the test's own.
  const context = await browser.newContext({
    viewport: { width: 1280, height: 900 },
    ignoreHTTPSErrors: true,
  });
  context.setDefaultTimeout(15_000);
  // Chrome asks the person before a page reaches this computer's network;
  // here the person allows it.
  if (name.startsWith("chromium") && name !== "chromium-unallowed" && name !== "chromium-denied")
    await context.grantPermissions(["local-network-access"], { origin: app });
  // Or the person has blocked it for the page.
  if (name === "chromium-denied") {
    const cdp = await browser.newBrowserCDPSession();
    const page = await context.newPage();
    const { targetInfos } = await cdp.send("Target.getTargets");
    const { browserContextId } = targetInfos.find((t) => t.type === "page");
    for (const permission of ["loopback-network", "local-network"])
      await cdp.send("Browser.setPermission", {
        permission: { name: permission },
        setting: "denied",
        origin: app,
        browserContextId,
      });
    await page.close();
  }
  await context.route(`${app}/**`, async (route) => {
    const path = normalize(new URL(route.request().url()).pathname).replace(/^\/+/, "");
    const file = path && extname(path) ? path : "index.html";
    try {
      const body = await readFile(join("/web", file));
      await route.fulfill({
        body,
        contentType: types[extname(file)] ?? "application/octet-stream",
      });
    } catch {
      await route.fulfill({ status: 404 });
    }
  });
  const page = await context.newPage();
  page.on("pageerror", (error) => console.error(`${name}: page error: ${error.message}`));
  await page.goto(`${app}/`);
  const here = page.getByText("This computer", { exact: true });
  const field = page.getByRole("textbox", { name: "Pairing link, code or address" });
  const connect = page.getByRole("button", { name: "Connect", exact: true });
  const give = async (text) => {
    await field.fill(text);
    await connect.click();
  };
  // Where the browser would ask the person first, nothing on this
  // computer is asked about until they ask.
  // The field's button, while it is empty, looks.
  const find = page.getByRole("button", { name: "Find", exact: true });
  const relayed = page.getByText(`Using relay ${relay}`, { exact: true });
  if (name === "chromium-relay") {
    // On the official web app the field starts empty, and there is no
    // relay to look a code up at yet.
    assert.equal(await field.inputValue(), "");
    await give("abcd-2345");
    await page.getByText("Give your relay's address first, then the code.").waitFor();
    // Where nothing answers, it says so.
    await give("https://nothing.invalid");
    await page.getByText("No Vandra or relay answered at nothing.invalid.").waitFor();
    // A Node on the local network, over plain HTTP, is offered to open
    // directly, as this https page may not ask it.
    await give("desk:7878");
    const open = page.getByRole("link", { name: "Open http://desk:7878 to pair there" });
    assert.equal(await open.getAttribute("href"), "http://desk:7878/");
    // A relay given by its bare address is looked up, and a code there.
    await give(relay);
    await relayed.waitFor();
    await give("abcd-2345");
    await page.getByText("No Node has this code.").waitFor();
    await page.reload();
    await field.waitFor();
    assert.equal(await relayed.count(), 0, "kept the relay");
    // A relay link pasted, as its twin on another origin, is opened.
    await give(`https://elsewhere.example/#/relays/${relay}`);
    await relayed.waitFor();
    console.log(
      `${name}: an address found nothing, a Node over HTTP to open, a relay and a code there, then a pasted relay link`,
    );
  } else if (name === "chromium-refused") {
    await page.goto(`${app}/#/relays/${relay}`);
    await page
      .getByText("This relay does not let this page look up Nodes", { exact: false })
      .waitFor();
    console.log(`${name}: a relay that does not allow the page says so`);
  } else if (name === "chromium-lan") {
    // Another Node on the local network is listed. Given by a name this
    // https page may not dial, it is offered to open; by its address,
    // which the browser lets the page dial, it is knocked on from here.
    await page.getByRole("button", { name: "desk", exact: true }).waitFor();
    await give("desk");
    const open = page.getByRole("link", { name: "Open http://desk:7878 to pair there" });
    assert.equal(await open.getAttribute("href"), "http://desk:7878/");
    // Without a port, a Node's is tried too.
    await give(await deskAddress());
    const code = page.locator('[role=img][aria-label^="Pairing code"]');
    await code.waitFor();
    assert.equal(new URL(page.url()).origin, app, "left the page to knock");
    await writeFile(`/io/${name}.code`, (await code.textContent()).replace(/\s/g, ""));
    assert.equal(await answer(), "allow\n");
    await pastFirstLook(page, page.locator("[data-slot=machine-page]"));
    console.log(`${name}: listed a Node elsewhere, dialled it by its address and was let in`);
  } else if (name !== "chromium") {
    // None finds this computer's Node: WebKit may not reach it, so it is
    // not offered; Chromium, blocked, says so; not let, looks only when
    // asked.
    await field.waitFor();
    if (name === "webkit") {
      await page.waitForTimeout(1000);
      assert.equal(await find.count(), 0, "offered what WebKit blocks");
    } else if (name === "chromium-denied") {
      await page
        .getByText("Local network access is blocked for this site", { exact: false })
        .waitFor();
      assert.equal(await find.count(), 0, "offered what the person blocked");
      // A Node on the local network is offered to open instead of dialled.
      const desk = await deskAddress();
      await give(desk);
      await page.getByRole("link", { name: `Open http://${desk}:7878 to pair there` }).waitFor();
      assert.equal(
        await page
          .getByText("Local network access is blocked for this site", { exact: false })
          .count(),
        2,
      );
    } else {
      await page.waitForTimeout(1000);
      assert.equal(await here.count(), 0, "asked this computer unasked");
      await find.click();
      await page.getByText("Vandra was not found on this computer.", { exact: true }).waitFor();
    }
    assert.equal(
      await page.getByRole("link", { name: "No Vandra yet? Download" }).getAttribute("href"),
      "https://vandra.live",
    );
    await delay(6000);
    assert.equal(await here.count(), 0, "found the Node it may not reach");
    console.log(`${name}: no Node it may reach, so only the field to pair by`);
  } else {
    // Let already, it looks at once.
    await here.click();
    assert.equal(await find.count(), 0, "offered to look where it already looked");
    const code = page.locator('[role=img][aria-label^="Pairing code"]');
    await code.waitFor();
    await writeFile(`/io/${name}.code`, (await code.textContent()).replace(/\s/g, ""));
    assert.equal(await answer(), "allow\n");
    await pastFirstLook(page, page.locator("[data-slot=machine-page]"));
    assert.ok(!new URL(page.url()).hash.includes("secret="));
    console.log(`${name}: found this computer's Node, knocked, and was let in`);
  }
} finally {
  clearTimeout(timeout);
  await browser?.close();
}
