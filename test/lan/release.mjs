import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { createServer } from "node:net";
import { setTimeout as delay } from "node:timers/promises";
import { promisify } from "node:util";
import { chromium } from "playwright";
import { pastFirstLook } from "./firstLook.mjs";
import { archive } from "./releaseArchive.mjs";

const root = await mkdtemp("/tmp/vandra-gate-");
const codeSelector = '[role=img][aria-label^="Pairing code"]';
let stage = "verify previous";
let child;
let browser;

async function stop() {
  const closing = browser?.close();
  browser = undefined;
  if (child && child.exitCode === null && child.signalCode === null) {
    const exited = once(child, "exit");
    child.kill();
    const timer = setTimeout(() => child.kill("SIGKILL"), 5000);
    await exited;
    clearTimeout(timer);
  }
  child = undefined;
  await closing;
}

async function until(check) {
  const deadline = Date.now() + 15000;
  while (Date.now() < deadline) {
    assert.equal(child.exitCode, null);
    assert.equal(child.signalCode, null);
    if (await check()) return;
    await delay(150);
  }
  throw new Error();
}

async function identity(page, cli) {
  const devices = (await cli("devices")).trim().split("\n").slice(1);
  const count = devices.length;
  assert.equal(count, 2);
  const ids = await page.evaluate(async () => {
    const open = indexedDB.open("vandra-device");
    const db = await new Promise((resolve, reject) => {
      open.onerror = () => reject(open.error);
      open.onsuccess = () => resolve(open.result);
    });
    try {
      const request = db.transaction("device").objectStore("device").get("self");
      const self = await new Promise((resolve, reject) => {
        request.onerror = () => reject(request.error);
        request.onsuccess = () => resolve(request.result);
      });
      return [self.sealed.publicKey, self.network, self.node].map((value) => {
        if (value.length !== 32) throw new Error();
        return [...value];
      });
    } finally {
      db.close();
    }
  });
  assert.ok(
    devices.some((line) => line.startsWith(Buffer.from(ids[0]).toString("hex").slice(0, 12))),
  );
  return { ids, count };
}

async function watchInvitations(page, report) {
  // Keep the verdict in the driver even if the offending document reloads.
  const invite = /secret=|\/invites?(?:[/?#]|$)|\/pair(?:[/?#]|$)|%2finvites?%2f/i;
  page.on("framenavigated", (frame) => {
    if (invite.test(frame.url())) report();
  });
  await page.exposeFunction("reportInvitation", report);
  await page.addInitScript(
    ({ pattern, selector }) => {
      const route = new RegExp(pattern, "i");
      const checkURL = (url) => {
        if (route.test(url)) void window.reportInvitation();
      };
      checkURL(location.href);
      window.addEventListener("hashchange", (event) => checkURL(event.newURL));
      const label = "Pair this browser instead";
      const pairing = (node) => node.textContent.trim() === label;
      function containsInvitation(nodes, button) {
        for (const node of nodes) {
          // Detached text and wrappers retain their button context on the record target.
          if (!(node instanceof Text || node instanceof Element)) continue;
          if (button && pairing(node)) return true;
          if (!(node instanceof Element)) continue;
          if (node.matches(selector) || node.querySelector(selector)) return true;
          if (node.matches("button") && pairing(node)) return true;
          if ([...node.querySelectorAll("button")].some(pairing)) return true;
        }
        return false;
      }
      function invitation(record) {
        const target = record.target;
        const element = target instanceof Element ? target : target.parentElement;
        const button = element?.closest("button");
        // A second edit can replace the label before the observer runs.
        if (button && (pairing(button) || record.oldValue?.trim() === label)) return true;
        if (element?.matches(selector)) return true;
        return (
          containsInvitation(record.addedNodes, button) ||
          containsInvitation(record.removedNodes, button)
        );
      }
      const observer = new MutationObserver((records) => {
        if (records.some(invitation)) {
          observer.disconnect();
          void window.reportInvitation();
        }
      });
      observer.observe(document, {
        childList: true,
        subtree: true,
        characterData: true,
        characterDataOldValue: true,
        attributeFilter: ["placeholder", "role", "aria-label"],
      });
    },
    {
      pattern: invite.source,
      selector: [
        codeSelector,
        '[placeholder="Paste an invite link or HTTPS Node address"]',
        '[placeholder="Paste a pairing link, or an address"]',
        '[aria-label="Pairing link, code or address"]',
      ].join(", "),
    },
  );
}

async function pair(page, origin, cli, offline) {
  stage = "invite";
  const links = (await cli("pair")).split(/\s+/);
  const link = links.find((url) => url.startsWith(`${origin}/#/networks/`));
  assert.ok(link);
  stage = "approval";
  await page.goto(link);
  const output = page.locator(codeSelector);
  const here = page.getByRole("button", { name: "Pair this browser instead", exact: true });
  const landed = page.locator("[data-slot=machine-page]");
  const ready = landed.or(page.getByRole("button", { name: "Continue", exact: true }));
  await here.or(output).or(ready).first().waitFor();
  if (await here.isVisible()) await here.click();
  await output.or(ready).first().waitFor();
  if (await output.isVisible()) {
    const code = (await output.textContent()).replace(/\s/g, "");
    assert.match(code, /^\d{6}$/);
    await cli("pair", "allow", code);
  }
  stage = "persist pairing";
  await page.waitForFunction(() => !location.hash.includes("secret="));
  if (!offline) await pastFirstLook(page, landed);
  assert.ok(!page.url().includes("secret="));
}

async function createSession(cli, home) {
  const title = `gate-${randomUUID().slice(0, 10)}`;
  stage = "create session";
  const args = JSON.stringify({ agent: "fake", cwd: home, title });
  const created = JSON.parse(await cli("call", "session.create", args));
  const session = created.id ?? created.session?.id;
  assert.ok(session);
  return { title, session };
}

async function roundTrip(page, cli, { title, session }) {
  const text = `hello-${randomUUID()}`;
  stage = "live session";
  const composer = page.getByRole("textbox", { name: "Message the agent", exact: true });
  const previous = (await composer.isVisible()) ? await composer.elementHandle() : null;
  await page
    .locator('[data-slot="conversation"]')
    .getByText(title, { exact: true })
    .first()
    .click();
  stage = "open session";
  await page.waitForFunction((id) => location.hash.includes(id), session);
  stage = "composer";
  if (previous) await previous.waitForElementState("hidden");
  await composer.fill(text);
  stage = "browser send";
  await page.getByRole("button", { name: "Send", exact: true }).click();
  stage = "Node reply";
  const read = () => cli("call", "session.read", JSON.stringify({ session }));
  await until(async () => (await read()).includes(`You said: ${text}`));
  stage = "live reply";
  await page.getByText(`You said: ${text}`, { exact: true }).waitFor();
}

async function exercise(home, address, helper, prior, offline = false) {
  const origin = `http://${address}`;
  const env = {
    HOME: home,
    TMPDIR: home,
    PATH: "/usr/bin:/bin:/usr/sbin:/sbin",
    LANG: "en_US.UTF-8",
  };
  const dir = ["--dir", `${home}/state`];
  const options = { cwd: home, env, timeout: 5000, maxBuffer: 1048576, killSignal: "SIGKILL" };
  async function cli(command, ...args) {
    const action = command === "pair" && args[0] === "allow" ? [args.shift()] : [];
    const argv = [command, ...action, ...dir, ...args];
    return (await promisify(execFile)(helper, argv, options)).stdout;
  }
  stage = "Node startup";
  const args = [
    "node",
    ...dir,
    "--scratch",
    `${home}/scratch`,
    "--listen",
    address,
    "--agents",
    "fake",
    "--log",
    `${home}/node.log`,
  ];
  child = spawn(helper, args, { cwd: home, env, stdio: "ignore" });
  await once(child, "spawn");
  await until(() =>
    cli("devices").then(
      () => true,
      () => false,
    ),
  );
  if (!prior) await cli("call", "api.catalogue");
  stage = "Chrome startup";
  browser = await chromium.launchPersistentContext(`${home}/profile`, {
    channel: "chrome",
    headless: true,
    env,
    timeout: 20000,
    serviceWorkers: "block",
    args: [
      "--disable-background-networking",
      "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
    ],
  });
  browser.setDefaultTimeout(15000);
  await browser.route("**/*", (route) =>
    new URL(route.request().url()).origin === origin ? route.continue() : route.abort(),
  );
  const page = await browser.newPage();
  let failed = false;
  page.on("pageerror", () => {
    failed = true;
  });
  page.on("crash", () => {
    failed = true;
  });
  let invited = false;
  if (prior) {
    stage = "restore profile";
    await watchInvitations(page, () => {
      invited = true;
    });
    await page.goto(origin);
    await pastFirstLook(page, page.getByText(prior.title, { exact: true }));
  } else {
    await pair(page, origin, cli, offline);
  }
  stage = "device identity";
  const ids = await identity(page, cli);
  if (prior) {
    assert.deepEqual(ids, prior.ids);
    console.log("upgrade: identity preserved");
    await roundTrip(page, cli, prior);
    console.log("upgrade: existing session passed");
  }
  const result = await createSession(cli, home);
  if (!offline) await roundTrip(page, cli, result);
  stage = "identity after reply";
  assert.deepEqual(await identity(page, cli), ids);
  stage = "shutdown";
  await stop();
  stage = "unexpected invitation";
  assert.ok(!invited);
  stage = "browser health";
  assert.ok(!failed);
  return { ...result, ids };
}

async function scenario(name, first, next) {
  console.log(`${name}: starting`);
  const home = `${root}/${name}`;
  await mkdir(home);
  const server = createServer();
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const address = `127.0.0.1:${server.address().port}`;
  server.close();
  await once(server, "close");
  const prior = await exercise(
    home,
    address,
    first.helper,
    undefined,
    next && first.version === "0.2.100",
  );
  if (next) {
    console.log("upgrade: reopening paired profile");
    await exercise(home, address, next.helper, prior);
  }
  console.log(`${name}: passed`);
}

async function shutdown() {
  try {
    await stop();
  } finally {
    await rm(root, { recursive: true, force: true });
  }
}

function abort() {
  console.error(`release handshake interrupted at ${stage}`);
  setTimeout(() => process.exit(1), 10000).unref();
  void shutdown().finally(() => process.exit(1));
}

const watchdog = setTimeout(abort, 300000);
process.once("SIGTERM", abort);
process.once("SIGINT", abort);
try {
  const previous = await archive("previous", root);
  stage = "verify candidate";
  const candidate = await archive("candidate", root);
  assert.ok(candidate.version.localeCompare(previous.version, "en", { numeric: true }) > 0);
  await scenario("fresh", candidate);
  await scenario("upgrade", previous, candidate);
} catch (error) {
  const kind =
    error instanceof assert.AssertionError
      ? "assertion"
      : error.code === 1
        ? "command"
        : "operation";
  console.error(`release handshake failed at ${stage} (${kind})`);
  process.exitCode = 1;
} finally {
  await shutdown();
  clearTimeout(watchdog);
}
