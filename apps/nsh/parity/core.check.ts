import { open, test } from "nsh/test";
import fixture from "../.nsh/node.json";

test("parity core", async () => {
  const app = await open("../ParityProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1440,
    height: 900,
    colorScheme: "light",
    storage: { "native-preferences": JSON.stringify({ theme: "system", language: "en" }) },
  });
  await app.setViewport(1440, 900);
  const state = () => JSON.parse(app.storage().client || "{}");
  let theme = "light";
  const shot = async (name: string) => {
    await app.screenshot(`.nsh/parity/native-${theme}-${name}.png`);
  };
  await app.waitUntil(() => state().phase === "unpaired");
  await shot("pairing");
  await app.setColorScheme("dark");
  theme = "dark";
  await shot("pairing");
  theme = "light";
  await app.setColorScheme("light");
  await app.type("id:pair-link", fixture.invite);
  await app.press("id:pair");
  await app.waitUntil(() => state().connected && state().agents.length > 0, { timeout: 15000 });
  for (theme of ["light", "dark"]) {
    await app.setColorScheme(theme as "light" | "dark");
    await app.press("label:Rename Network");
    await shot("network-name-dialog");
    if (theme === "light") {
      await app.clear("id:rename-network");
      await app.type("id:rename-network", "Synthetic renamed network");
      await app.press("role:button[Save]");
      await app.waitUntil(() => state().networkName === "Synthetic renamed network");
      await app.press("label:Rename Network");
      await app.clear("id:rename-network");
      await app.type("id:rename-network", "Synthetic native test");
      await app.press("role:button[Save]");
      await app.waitUntil(() => state().networkName === "Synthetic native test");
    } else await app.press("role:button[Cancel]");
    await app.press("label:Projects");
    await shot("home");
    await app.press("role:button[New conversation] >> nth=0");
    await shot("new");
    if (!state().sessions.length) {
      await app.keyboard.press("mod+shift+1");
      await app.waitUntil(() => app.storage().seeded === "true" || !!app.storage()["seed-error"], {
        timeout: 60000,
      });
      if (app.storage()["seed-error"]) throw new Error(app.storage()["seed-error"]);
    }
    await app.wait(500);
    for (const [title, name] of [
      ["Images", "images"],
      ["Diff", "diff"],
      ["Plan", "plan"],
      ["Permission request", "permission"],
      ["Questions", "questions"],
      ["Running and queue", "running-queue"],
      ["Markdown and tools", "conversation"],
    ]) {
      const row = state().sessions.find((r: { id: string; title: string }) => r.title === title);
      await app.press(`id:sidebar-row:${row.id} >> role:button >> nth=0`);
      await app.waitUntil(
        () =>
          state().sessions.find((r: { id: string; title: string }) => r.id === state().selected)
            ?.title === title,
      );
      await app.wait(300);
      await shot(name!);
      if (name === "diff") {
        const tool = state().items.find(
          (item: { id: string; kind: string }) => item.kind === "toolCall",
        );
        await app.press(`id:${tool.id}:work`);
        await app.press(`id:${tool.id}`);
        await shot("diff-expanded");
      }
      if (name === "images") {
        await app.waitFor("role:button[Image] >> nth=0");
        await app.wait(1000);
        await shot("images-loaded");
        await app.press("role:button[Image] >> nth=0");
        await shot("image-viewer");
        await app.press("role:button[Image] >> nth=0");
      }
      if (name === "questions") {
        await app.press("role:button[Chat instead]");
        await app.type("id:message:editor", "A synthetic draft while answering.");
        await shot("questions-chat");
        await app.press("role:button[Back to question]");
      }
    }
    await shot("conversation");
    await app.press("label:Conversation actions");
    await shot("conversation-menu");
    await app.press("role:menuitem[Rename]");
    await shot("conversation-rename");
    await app.press("role:button[Cancel]");
    await app.setViewport(1100, 900);
    await shot("shell-1100");
    await app.setViewport(1440, 900);
    await app.clear("id:message:editor");
    await app.type("id:message:editor", "A synthetic draft for comparison.");
    await shot("composer-typing");
    await app.clear("id:message:editor");
    await app.type("id:message:editor", "@");
    await shot("mentions");
    await app.keyboard.press("escape");
    await app.clear("id:message:editor");
    await app.type("id:message:editor", "/");
    await shot("slash");
    await app.keyboard.press("escape");
    await app.clear("id:message:editor");
    await app.keyboard.press("mod+k");
    await shot("search");
    await app.type("label:Search projects and conversations, or type a path", "Questions");
    await shot("search-filtered");
    await app.keyboard.press("enter");
    await app.waitUntil(
      () =>
        state().sessions.find((row: { id: string; title: string }) => row.id === state().selected)
          ?.title === "Questions",
    );
    await app.keyboard.press("mod+k");
    await app.type("label:Search projects and conversations, or type a path", "Markdown and tools");
    await app.keyboard.press("enter");
    await app.waitUntil(
      () =>
        state().sessions.find((row: { id: string; title: string }) => row.id === state().selected)
          ?.title === "Markdown and tools",
    );

    await app.hover(`id:sidebar-row:${state().sessions[0].cwd}`);
    await app.press("label:More for synthetic-project");
    await shot("project-menu");
    await app.press("role:menuitem[Open project]");
    await shot("project");
    await app.press("id:machine-page");
    await shot("machine");
    await app.press("id:network-page");
    await shot("network");
    await app.press("id:usage-page");
    await shot("usage");
    await app.press("label:Settings");
    await shot("settings");
    await app.press("id:network-page");
    await app.press("label:Rename Network");
    await shot("network-name");
    await app.press("role:button[Cancel]");
    await app.press("id:pair-device-page");
    await shot("pair-device");
    await app.press("id:network-page");
    await app.press("role:button[Add a relay]");
    await shot("relays");
    for (const [label, name] of [
      ["Local network", "lan"],
      ["HTTPS", "https"],
      ["Password", "password"],
    ]) {
      await app.press("id:machine-page");
      await app.press(`role:button[${label}]`);
      await shot(name!);
    }
    await app.press("label:Settings");
    await app.press("role:button[Updates]");
    await shot("updates");
    await app.press("id:network-page");
    await app.press("role:button[Add a machine]");
    await shot("add-machine");
    await app.press("label:Settings");
    for (const [id, name] of [
      ["providers-page", "providers"],
      ["devices-page", "devices"],
      ["defaults-page", "defaults"],
    ]) {
      if (name === "devices") {
        await app.press("id:network-page");
        await app.press("role:button[Devices]");
      } else if (name === "defaults") await app.press("role:button[Agent-started sessions]");
      else await app.press(`id:${id}`);
      await shot(name!);
      if (name === "providers") {
        if (!state().providers.length) {
          await app.press("role:button[Compatible endpoint]");
          await app.type("id:provider-name", "Synthetic endpoint");
          await app.type("id:provider-url", fixture.provider);
          await app.press("role:switch[Takes no key]");
          await app.press("role:button[Fetch]");
          await app.press("role:switch[synthetic-model · openai.responses]");
          await app.press("id:provider-save");
          await app.waitUntil(() =>
            state().providers.some(
              (provider: { name: string }) => provider.name === "Synthetic endpoint",
            ),
          );
        } else await app.press("Synthetic endpoint");
        await shot("provider-editor");
        await app.press("role:button[Delete]");
        await shot("provider-delete");
        await app.press("role:alertdialog >> role:button[Cancel]");
      }
      await app.press("label:Settings");
    }
    await app.press("role:button[Speech recognition]");
    await shot("speech");
    await app.press("label:Sharing");
    await shot("sharing");
    for (const [label, name] of [
      ["With me", "with-me"],
      ["By me", "by-me"],
      ["Reviews", "reviews"],
      ["Activity", "activity"],
    ]) {
      await app.press(`role:button[${label}] >> nth=0`);
      await shot(`sharing-${name}`);
    }
    await app.press("role:button[Overview] >> nth=0");
    await app.press("role:button[Projects] >> nth=0");
    const conversation = state().sessions.find(
      (row: { id: string; title: string }) => row.title === "Markdown and tools",
    );
    await app.press(`id:sidebar-row:${conversation.id} >> role:button >> nth=0`);
    await app.waitUntil(() => state().selected === conversation.id);
    await app.press("id:browser-panel");
    await shot("browser");
    await app.keyboard.press("mod+shift+4");
    await app.waitUntil(
      () => {
        const browser = JSON.parse(app.storage()["browser-state"] || "{}");
        return browser.frames > 0 || !!browser.error || !!app.storage()["browser-error"];
      },
      { timeout: 20000 },
    );
    const browser = JSON.parse(app.storage()["browser-state"] || "{}");
    if (browser.error || app.storage()["browser-error"])
      throw new Error(browser.error || app.storage()["browser-error"]);
    await app.wait(500);
    await shot("browser-single");
    await app.press("role:button[Expand panel]");
    await shot("browser-expanded");
    await app.press("role:button[Restore panel]");
    await app.keyboard.press("mod+shift+5");
    await app.waitUntil(
      () => {
        const held = JSON.parse(app.storage()["browser-state"] || "{}");
        return held.frames > 1 && held.panes === 2;
      },
      {
        timeout: 15000,
      },
    );
    await app.wait(500);
    await shot("browser-split");
    await app.press("id:browser-panel");
    await app.press("role:button[Attach files]");
    await app.wait(200);
    await shot("composer-attachments");
    await app.keyboard.press("mod+shift+2");
    await app.waitUntil(
      () => app.storage()["guest-ready"] === "true" || !!app.storage()["guest-error"],
      { timeout: 15000 },
    );
    if (app.storage()["guest-error"]) throw new Error(app.storage()["guest-error"]);
    await app.wait(500);
    await shot("guest");
    await app.press("role:button[Back to sharing]");
  }
  console.log(`PARITY_SHARES ${app.storage()["web-share-links"]}`);
}, 150000);
