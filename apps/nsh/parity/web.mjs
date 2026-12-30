import fs from "node:fs/promises";
import { chromium } from "playwright";

const config = JSON.parse(await fs.readFile(new URL("../.nsh/node.json", import.meta.url), "utf8"));
const output = new URL("../.nsh/parity/", import.meta.url);
await fs.mkdir(output, { recursive: true });
const nativeLog = await fs.readFile(new URL("native-run.log", output), "utf8");
const shareLinks = JSON.parse(nativeLog.match(/PARITY_SHARES (\[[^\n]+\])/)?.[1] ?? "[]");
const browser = await chromium.launch({ headless: true });
try {
  for (const theme of ["light", "dark"]) {
    const context = await browser.newContext({
      viewport: { width: 1440, height: 900 },
      colorScheme: theme,
      reducedMotion: "reduce",
      timezoneId: Intl.DateTimeFormat().resolvedOptions().timeZone,
    });
    const page = await context.newPage();
    await page.goto(new URL(config.invite).origin);
    await page.waitForTimeout(600);
    await page.screenshot({ path: new URL(`web-${theme}-pairing.png`, output).pathname });
    const tile = page.getByText("Synthetic native test", { exact: true });
    if (await tile.count()) await tile.first().click();
    await page.waitForTimeout(3000);
    await fs.writeFile(
      new URL(`web-${theme}-outline.txt`, output),
      (await page.locator("body").textContent()) ?? "",
    );
    await page.screenshot({ path: new URL(`web-${theme}-initial.png`, output).pathname });
    await page.getByRole("button", { name: "Rename Network", exact: true }).click();
    await page.screenshot({ path: new URL(`web-${theme}-network-name.png`, output).pathname });
    await page.keyboard.press("Escape");
    const routes = {
      project: `p/${encodeURIComponent(config.project.replace(/^\/var\//, "/private/var/"))}`,
      home: "",
      new: "new",
      machine: "new/none",
      network: "devices",
      usage: "usage",
      settings: "settings",

      "pair-device": "devices/pair",
      relays: "relays",
      lan: "devices/lan",
      https: "devices/https",
      password: "devices/password",
      updates: "settings/updates",
      "add-machine": "nodes/add",
      providers: "providers",
      devices: "devices",
      defaults: "settings/agent-sessions",
      voice: "settings/voice",
      speech: "settings/speech-recognition",
      sharing: "sharing",
      "sharing-with-me": "sharing/with-me",
      "sharing-by-me": "sharing/by-me",
      "sharing-reviews": "sharing/reviews",
      "sharing-activity": "sharing/activity",
    };
    for (const [name, route] of Object.entries(routes)) {
      await page.goto(`${new URL(config.invite).origin}/#/${route}`);
      await page.waitForTimeout(400);
      await page.mouse.move(1430, 890);
      await page.screenshot({ path: new URL(`web-${theme}-${name}.png`, output).pathname });
      if (name === "providers") {
        await page.getByText("Synthetic endpoint", { exact: true }).first().click();
        await page.waitForTimeout(400);
        await page.screenshot({
          path: new URL(`web-${theme}-provider-editor.png`, output).pathname,
        });
        await page.getByRole("button", { name: "Delete", exact: true }).click();
        await page.screenshot({
          path: new URL(`web-${theme}-provider-delete.png`, output).pathname,
        });
        await page
          .getByRole("alertdialog")
          .getByRole("button", { name: "Cancel", exact: true })
          .click();
      }
      await fs.writeFile(
        new URL(`web-${theme}-${name}.json`, output),
        JSON.stringify(
          await page.locator("h1,h2,button,input,label").evaluateAll((nodes) =>
            nodes.slice(0, 160).map((el) => {
              const b = el.getBoundingClientRect(),
                s = getComputedStyle(el);
              return {
                text: el.textContent?.slice(0, 100),
                x: b.x,
                y: b.y,
                w: b.width,
                h: b.height,
                font: s.font,
                fontWeight: s.fontWeight,
                color: s.color,
                background: s.backgroundColor,
                radius: s.borderRadius,
              };
            }),
          ),
          null,
          2,
        ),
      );
    }
    await page.goto(`${new URL(config.invite).origin}/#/`);
    await page.waitForTimeout(300);
    const showAll = page.getByRole("button", { name: /^Show all/ });
    if (await showAll.count()) await showAll.first().click();
    const conversations = await page
      .locator('a[href*="/c/"]')
      .evaluateAll((nodes) =>
        nodes.map((n) => ({ title: n.textContent, href: n.getAttribute("href") })),
      );
    for (const [title, name] of [
      ["Images", "images"],
      ["Diff", "diff"],
      ["Plan", "plan"],
      ["Permission request", "permission"],
      ["Questions", "questions"],
      ["Running and queue", "running-queue"],
      ["Markdown and tools", "conversation"],
    ]) {
      const row = conversations.find((c) => c.title?.includes(title));
      if (!row) throw new Error(`Missing synthetic conversation: ${title}`);
      await page.goto(`${new URL(config.invite).origin}/${row.href}`);
      await page.waitForTimeout(500);
      await page.screenshot({ path: new URL(`web-${theme}-${name}.png`, output).pathname });
      if (name === "diff") {
        await page.getByRole("button", { name: /Worked for/ }).click();
        await page.getByRole("button", { name: /Edited synthetic/ }).click();
        await page.screenshot({ path: new URL(`web-${theme}-diff-expanded.png`, output).pathname });
      }
      if (name === "images") {
        await page.screenshot({ path: new URL(`web-${theme}-images-loaded.png`, output).pathname });
        await page.locator('[data-slot="media-gallery-open"]').first().click();
        await page.screenshot({ path: new URL(`web-${theme}-image-viewer.png`, output).pathname });
        await page.keyboard.press("Escape");
      }
      if (name === "questions") {
        await page.getByRole("button", { name: "Chat instead", exact: true }).click();
        await page
          .locator('[contenteditable="true"]')
          .first()
          .fill("A synthetic draft while answering.");
        await page.screenshot({
          path: new URL(`web-${theme}-questions-chat.png`, output).pathname,
        });
      }
    }
    const conversation = conversations.find((c) => c.title?.includes("Markdown and tools"))?.href;
    if (conversation) {
      await page.goto(`${new URL(config.invite).origin}/${conversation}`);
      await page.waitForTimeout(500);
      await page.screenshot({ path: new URL(`web-${theme}-conversation.png`, output).pathname });
      await page.getByRole("button", { name: "More", exact: true }).first().click();
      await page.screenshot({
        path: new URL(`web-${theme}-conversation-menu.png`, output).pathname,
      });
      await page.getByRole("menuitem", { name: "Rename…", exact: true }).click();
      await page.screenshot({
        path: new URL(`web-${theme}-conversation-rename.png`, output).pathname,
      });
      await page.getByRole("button", { name: "Cancel", exact: true }).click();
      await page.setViewportSize({ width: 1100, height: 900 });
      await page.screenshot({ path: new URL(`web-${theme}-shell-1100.png`, output).pathname });
      await page.setViewportSize({ width: 1440, height: 900 });
      const editor = page.locator('[contenteditable="true"]').first();
      await editor.fill("A synthetic draft for comparison.");
      await page.screenshot({ path: new URL(`web-${theme}-composer-typing.png`, output).pathname });
      await editor.fill("@");
      await page.waitForTimeout(300);
      await page.screenshot({ path: new URL(`web-${theme}-mentions.png`, output).pathname });
      await page.keyboard.press("Escape");
      await editor.fill("/");
      await page.waitForTimeout(300);
      await page.screenshot({ path: new URL(`web-${theme}-slash.png`, output).pathname });
      await page.keyboard.press("Escape");
      await editor.fill("");
      await page.keyboard.press("Meta+k");
      await page.screenshot({ path: new URL(`web-${theme}-search.png`, output).pathname });
    }
    await page.keyboard.press("Escape");
    await page
      .locator('input[type="file"]')
      .first()
      .setInputFiles({
        name: "synthetic.txt",
        mimeType: "text/plain",
        buffer: Buffer.from("Synthetic attachment bytes."),
      });
    await page.waitForTimeout(200);
    await page.screenshot({
      path: new URL(`web-${theme}-composer-attachments.png`, output).pathname,
    });
    await page.getByRole("button", { name: "Browser", exact: true }).click();
    await page.getByPlaceholder("Enter an address", { exact: true }).fill(config.browser);
    await page.getByPlaceholder("Enter an address", { exact: true }).press("Enter");
    await page.waitForTimeout(2000);
    await page.screenshot({ path: new URL(`web-${theme}-browser-split.png`, output).pathname });
    await page.getByRole("button", { name: "Expand", exact: true }).click();
    await page.waitForTimeout(500);
    await page.screenshot({ path: new URL(`web-${theme}-browser-single.png`, output).pathname });
    await context.close();
    const guestContext = await browser.newContext({
      viewport: { width: 1440, height: 900 },
      colorScheme: theme,
      reducedMotion: "reduce",
    });
    const guestPage = await guestContext.newPage();
    const link = shareLinks[theme === "light" ? 0 : 1];
    if (!link) throw new Error("Synthetic guest link was not exported");
    await guestPage.goto(link);
    await guestPage.locator("#guest-name").fill("Synthetic reader");
    await guestPage
      .locator("form")
      .filter({ has: guestPage.locator("#guest-name") })
      .getByRole("button", { name: /Open/ })
      .click();
    await guestPage.getByText("Synthetic release notes", { exact: true }).waitFor();
    await guestPage.waitForTimeout(500);
    await guestPage.screenshot({ path: new URL(`web-${theme}-guest.png`, output).pathname });
    await guestContext.close();
  }
} finally {
  await browser.close();
}
