import { BotIcon, ChatGptIcon, ClaudeIcon, Rocket01Icon } from "@hugeicons/core-free-icons";
import { expect, open, test } from "nsh/test";
import { agentMark } from "./src/shared/agent-marks.ts";

async function expectRowIcon(id: string, agent: string) {
  const app = await open("./SidebarIconsProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 640,
    storage: { mode: "agents" },
  });
  await app.waitFor("text:Checkout flow");
  await app.waitFor("text:Quick check");

  expect(app.count(`id:sidebar-icon:${id}`)).toBe(1);
  expect(app.count(`id:sidebar-agent-mark:${id}:${agent}`)).toBe(1);
  const box = app.layout(`id:sidebar-agent-mark:${id}:${agent}`);
  expect(box).not.toBeNull();
  expect(box!.width).toBe(16);
  expect(box!.height).toBe(16);
  expect(box!.hidden).toBe(false);
  expect(box!.clipped).toBe(false);
  return app;
}

test("Claude session renders Claude mark (parent and child rows)", async () => {
  expect(agentMark("claude")).toBe(ClaudeIcon);
  const app = await expectRowIcon("aaaaaaaaaaaaaaaaaaaaaaaaaa", "claude");
  expect(app.count("id:sidebar-agent-mark:aaaaaaaaaaaaaaaaaaaaaaaaae:claude")).toBe(1);
});

test("Codex session renders Codex mark (project and loose rows)", async () => {
  expect(agentMark("codex")).toBe(ChatGptIcon);
  const app = await expectRowIcon("bbbbbbbbbbbbbbbbbbbbbbbbba", "codex");
  expect(app.count("id:sidebar-agent-mark:eeeeeeeeeeeeeeeeeeeeeeeeea:codex")).toBe(1);
});

test("agy session renders Rocket mark", async () => {
  expect(agentMark("agy")).toBe(Rocket01Icon);
  await expectRowIcon("ddddddddddddddddddddddddda", "agy");
});

test("pi session renders Pi mark", async () => {
  const pi = agentMark("pi");
  expect(pi).not.toBe(BotIcon);
  expect(pi).not.toBe(ClaudeIcon);
  expect(pi).not.toBe(ChatGptIcon);
  expect(pi).not.toBe(Rocket01Icon);
  await expectRowIcon("ccccccccccccccccccccccccca", "pi");
});

test("unknown agent falls back to robot mark", async () => {
  expect(agentMark("custom-unknown")).toBe(BotIcon);
  expect(agentMark("")).toBe(BotIcon);
  await expectRowIcon("fffffffffffffffffffffffffa", "custom-unknown");
});

test("3700 sessions across 2 nodes stay fast on node switch", async () => {
  const app = await open("./SidebarIconsProbe.tsx", {
    platform: "macos",
    width: 960,
    height: 640,
    storage: { mode: "scale" },
  });
  await app.waitFor("text:node:node-a");
  const t0 = Date.now();
  await app.press("id:switch-node");
  await app.waitFor("text:node:node-b");
  const switchMs = Date.now() - t0;
  console.log("SIDEBAR_3700_SWITCH_MS=" + switchMs);
  expect(switchMs).toBeLessThan(2000);
});
