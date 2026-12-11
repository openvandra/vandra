import assert from "node:assert/strict";
import { readFile, writeFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";
import { chromium, devices, webkit } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";

const [name, link] = process.argv.slice(2);
assert.ok(
  ["chromium", "webkit", "deny", "revoke-chromium", "revoke-webkit"].includes(name),
  `unknown case: ${name}`,
);
assert.ok(link, "missing invite link");
const engine = name.endsWith("webkit") ? webkit : chromium;
const device = devices[name.endsWith("webkit") ? "iPhone 15" : "Pixel 7"];
let browser;
let page;

// Bound the whole case, including browser startup and shutdown.
const timeout = setTimeout(() => {
  console.error(`${name}: timed out after 75 seconds`);
  process.exit(1);
}, 75_000);

async function answer() {
  const path = `/io/${name}.answer`;
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    try {
      return await readFile(path, "utf8");
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    await delay(100);
  }
  throw new Error(`timed out waiting for ${path}`);
}

async function workspace() {
  await pastFirstLook(page, page.locator("[data-slot=machine-page]"));
  // The fake agent's model reaches the page only over the Node connection;
  // a phone layout does not render the sidebar's connection mark.
  await page.waitForFunction(() => document.body.textContent.includes("Default · Sonnet"));
  assert.equal(await page.locator('[role=img][aria-label^="Pairing code"]').count(), 0);
  assert.ok(!new URL(page.url()).hash.includes("secret="), "invite remains in URL");
}

async function storedDevice() {
  return page.evaluate(
    () =>
      new Promise((resolve, reject) => {
        const open = indexedDB.open("vandra-device");
        open.onerror = () => reject(open.error);
        open.onsuccess = () => {
          const db = open.result;
          const tx = db.transaction(["device"], "readonly");
          const request = tx.objectStore("device").get("self");
          const roster = tx.objectStore("device").get("records");
          const keys = tx.objectStore("device").count("self");
          tx.onabort = () => reject(tx.error);
          tx.oncomplete = () => {
            resolve({
              keys: keys.result,
              kind: request.result?.sealed?.kind,
              publicKey: request.result?.sealed && [...request.result.sealed.publicKey],
              network: request.result?.network && [...request.result.network],
              node: request.result?.node && [...request.result.node],
              roster: (roster.result ?? []).map((record) => btoa(String.fromCharCode(...record))),
            });
            db.close();
          };
        };
      }),
  );
}

async function fullRoster() {
  const deadline = Date.now() + 15_000;
  let expected;
  while (Date.now() < deadline) {
    try {
      expected = JSON.parse(await readFile(`/io/${name}.roster`, "utf8")).records;
      break;
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    await delay(100);
  }
  assert.ok(expected?.length >= 3, "Node must hold genesis, node and member records");
  let stored;
  while (Date.now() < deadline) {
    stored = await storedDevice();
    if (stored.roster.length === expected.length) {
      assert.deepEqual(
        stored.roster.sort(),
        expected.sort(),
        "browser must retain the Node's full roster",
      );
      return stored;
    }
    await delay(100);
  }
  throw new Error(
    `browser did not persist the full Node roster: it holds ${stored?.roster.length} records, the Node ${expected.length}`,
  );
}

// Adds a project through the folder browser, against fixture folders the
// script created on the Node.
async function addProject() {
  await page
    .locator("[data-slot=machine-page]")
    .getByRole("button", { name: "Add project", exact: true })
    .click();
  const dialog = page.locator("[data-slot=project-dialog]");
  // The dialog opens with its project choices open, "Browse folders…"
  // among them; on a phone the folder picker then opens as a page of its
  // own, its Choose in the page's header.
  await page.getByRole("option", { name: "Browse folders…", exact: true }).click();
  await dialog.waitFor({ state: "detached" });
  const browser = page.locator("[data-slot=folder-picker-page]");
  const path = browser.locator("[data-folder-picker-path]");
  const shown = () => browser.locator("[data-viewer=files]");
  await browser.getByRole("button", { name: "Choose", exact: true }).click({ trial: true });
  // A partial or relative path leaves the last existing folder in place.
  await path.fill("relative/path");
  await path.press("Enter");
  assert.equal(
    await browser.getByRole("button", { name: "Choose", exact: true }).isEnabled(),
    true,
  );
  await path.fill("/srv/work");
  await path.press("Enter");
  await shown().getByText("beta", { exact: true }).waitFor();
  await shown().getByText("alpha", { exact: true }).waitFor();
  await shown().locator(`[aria-label="Git repository"]`).first().waitFor();
  await browser.getByRole("switch", { name: "Show hidden folders", exact: true }).click();
  await shown().getByText(".cache", { exact: true }).waitFor();
  const entries = shown().locator("[data-slot=files-viewer-row]");
  assert.deepEqual(
    (await entries.locator("[data-slot=files-viewer-name]").allTextContents()).sort(),
    [".cache", "alpha", "beta"],
  );
  await entries.filter({ hasText: "alpha" }).click();
  await page.waitForFunction(
    () =>
      document.querySelector("[data-slot=folder-picker-page] [data-folder-picker-path]")?.value ===
      "/srv/work/alpha",
  );
  await browser.getByRole("button", { name: "Choose", exact: true }).click();
  await browser.waitFor({ state: "detached" });
  // A project added opens to its page; the machine's page lists it.
  await page.locator('[data-slot=project-overview] [title="/srv/work/alpha"]').waitFor();
  await page.evaluate(() => {
    location.hash = "#/";
  });
  await page.locator('[data-slot=machine-project][data-path="/srv/work/alpha"]').waitFor();
  await writeFile(`/io/${name}.project`, "/srv/work/alpha\n");
}

// Lists the added project with its menu, and the folder only history knows
// apart, without one; both stay after a reload.
async function machineProjects() {
  const machine = page.locator("[data-slot=machine-page]");
  const row = machine.locator('[data-slot=machine-project][data-path="/srv/work/alpha"]');
  await row.getByRole("button", { name: "More for alpha" }).click();
  await page.getByRole("menuitem", { name: "Remove from sidebar" }).waitFor();
  await page.keyboard.press("Escape");
  const history = machine.locator('[data-slot=machine-project][data-path="/srv/work/beta"]');
  await history.waitFor();
  assert.equal(await history.getByRole("button", { name: "More for beta" }).count(), 0);
  await page.reload();
  await row.waitFor();
  await history.waitFor();
}

try {
  browser = await engine.launch();
  const context = await browser.newContext(device);
  context.setDefaultTimeout(15_000);
  page = await context.newPage();
  const pageErrors = [];
  page.on("pageerror", (error) => {
    console.error(`${name}: page error: ${error.message}`);
    pageErrors.push(error.message);
  });
  await page.goto(link);
  assert.deepEqual(
    await page.evaluate(() => [window.isSecureContext, typeof crypto.subtle]),
    [false, "undefined"],
    "LAN page must use an insecure context without WebCrypto",
  );
  const output = page.locator('[role=img][aria-label^="Pairing code"]');
  const here = page.getByRole("button", { name: "Pair this browser instead", exact: true });
  await output.or(here).first().waitFor();
  if (await here.isVisible()) await here.click();
  await output.waitFor();
  const code = (await output.textContent()).replace(/\s/g, "");
  assert.match(code, /^\d{6}$/);
  await writeFile(`/io/${name}.code`, code);
  assert.equal(await answer(), name === "deny" ? "deny\n" : "allow\n");

  if (name === "deny") {
    await page.getByText(/^Pairing failed: /).waitFor();
    const stored = await storedDevice();
    assert.equal(stored.keys, 0, "denied device keys must not be kept");
    assert.deepEqual(stored.roster, [], "denied device roster must not be kept");
  } else {
    await workspace();
    const stored = await fullRoster();
    assert.equal(stored.kind, "raw-v1", "LAN device must persist the noble keypair");
    assert.equal(stored.network.length, 32);
    assert.equal(stored.node.length, 32);
    // Watch from document creation so a transient pairing screen also fails.
    await page.addInitScript(() => {
      window.sawPairingCode = false;
      new MutationObserver(() => {
        if (document.querySelector('[role=img][aria-label^="Pairing code"]')) {
          window.sawPairingCode = true;
        }
      }).observe(document, { childList: true, subtree: true });
    });
    await page.reload();
    await workspace();
    assert.equal(await page.evaluate(() => window.sawPairingCode), false);
    await fullRoster();
    if (name === "chromium") {
      await addProject();
      await machineProjects();
    }
    if (name.startsWith("revoke-")) {
      const key = Array.from(stored.publicKey, (b) => b.toString(16).padStart(2, "0")).join("");
      assert.match(key, /^[0-9a-f]{64}$/);
      await writeFile(`/io/${name}.key`, key);
      await page.getByText("This device was removed.", { exact: true }).waitFor();
      const deadline = Date.now() + 5_000;
      let remaining;
      do {
        remaining = await storedDevice();
        if (remaining.keys === 0 && remaining.roster.length === 0) break;
        await delay(100);
      } while (Date.now() < deadline);
      assert.equal(remaining.keys, 0, "revoked device keys must be deleted");
      assert.deepEqual(remaining.roster, [], "revoked roster must be deleted");
      await delay(1_000);
      await page.getByText("This device was removed.", { exact: true }).waitFor();
    }
  }
  // Nothing the page does fails unhandled, a reload included.
  assert.deepEqual(pageErrors, [], "the page must raise no errors");
  console.log(`${name}: LAN pairing ${name === "deny" ? "denied" : "and reload passed"}`);
} catch (error) {
  console.error(`${name}: ${error.stack ?? error}`);
  if (page) {
    // biome-ignore lint/performance/useDomNodeTextContent: Rendered text keeps failure output readable.
    console.error(await page.locator("body").innerText({ timeout: 2_000 }).catch(String));
    await page.screenshot({ path: `/io/${name}.png`, timeout: 2_000 }).catch(() => {});
  }
  process.exitCode = 1;
} finally {
  await browser?.close();
  clearTimeout(timeout);
}
