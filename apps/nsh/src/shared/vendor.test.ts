import { expect, test } from "nsh/test";
import {
  agentDisplayName,
  parseAgentHost,
  resolveAgentBrand,
  stripTint,
  vendorForAgent,
  vendorForModel,
  vendorForProvider,
} from "./vendor.ts";

test("vendorForProvider and vendorForAgent resolve known vendors and ignore unknown or inherited keys", () => {
  expect(vendorForProvider("alibaba")).toBe("alibaba");
  expect(vendorForProvider("amazon")).toBe("amazon");
  expect(vendorForProvider("anthropic")).toBe("anthropic");
  expect(vendorForProvider("bytedance")).toBe("bytedance");
  expect(vendorForProvider("claude")).toBe("anthropic");
  expect(vendorForProvider("agent-account:claude")).toBe("anthropic");
  expect(vendorForProvider("agent-account:codex")).toBe("openai");
  expect(vendorForProvider("agent-account:agy")).toBe("google");
  expect(vendorForProvider("agent-account:agy-acp")).toBe("google");
  expect(vendorForProvider("agent-account:agy-herdr")).toBe("google");
  expect(vendorForProvider("agent-account:pi")).toBeUndefined();
  expect(vendorForProvider("deepseek")).toBe("deepseek");
  expect(vendorForProvider("google")).toBe("google");
  expect(vendorForProvider("meta")).toBe("meta");
  expect(vendorForProvider("minimax")).toBe("minimax");
  expect(vendorForProvider("mistral")).toBe("mistral");
  expect(vendorForProvider("moonshot")).toBe("moonshot");
  expect(vendorForProvider("nvidia")).toBe("nvidia");
  expect(vendorForProvider("openai")).toBe("openai");
  expect(vendorForProvider("openrouter")).toBe("openrouter");
  expect(vendorForProvider("xai")).toBe("xai");
  expect(vendorForProvider("zhipu")).toBe("zhipu");
  expect(vendorForProvider("endpoint")).toBeUndefined();
  expect(vendorForProvider("constructor")).toBeUndefined();
  expect(vendorForProvider("toString")).toBeUndefined();
  expect(vendorForProvider(undefined)).toBeUndefined();

  expect(vendorForAgent("claude")).toBe("anthropic");
  expect(vendorForAgent("codex")).toBe("openai");
  expect(vendorForAgent("agy")).toBe("google");
  expect(vendorForAgent("agy-acp")).toBe("google");
  expect(vendorForAgent("agy-herdr")).toBe("google");
  expect(vendorForAgent("claude-rex")).toBe("anthropic");
  expect(vendorForAgent("pi")).toBeUndefined();
  expect(vendorForAgent("omp")).toBeUndefined();
  expect(vendorForAgent("herdr")).toBeUndefined();
  expect(vendorForAgent("rex")).toBeUndefined();
  expect(vendorForAgent("constructor")).toBeUndefined();
});

test("resolveAgentBrand separates Pi, Oh-My-Pi, and composable Herdr/Rex host combinations", () => {
  expect(resolveAgentBrand("claude")).toEqual({
    base: "claudecode",
    host: undefined,
    hasBaseId: true,
  });
  expect(resolveAgentBrand("codex")).toEqual({ base: "codex", host: undefined, hasBaseId: true });
  expect(resolveAgentBrand("agy")).toEqual({
    base: "antigravity",
    host: undefined,
    hasBaseId: true,
  });
  expect(resolveAgentBrand("agy-acp")).toEqual({
    base: "antigravity",
    host: undefined,
    hasBaseId: true,
  });
  expect(resolveAgentBrand("pi")).toEqual({ base: "pi", host: undefined, hasBaseId: true });
  expect(resolveAgentBrand("omp")).toEqual({ base: "omp", host: undefined, hasBaseId: true });

  expect(resolveAgentBrand("agy-herdr")).toEqual({
    base: "antigravity",
    host: "herdr",
    hasBaseId: true,
  });
  expect(resolveAgentBrand("agy-rex")).toEqual({
    base: "antigravity",
    host: "rex",
    hasBaseId: true,
  });
  expect(resolveAgentBrand("claude-herdr")).toEqual({
    base: "claudecode",
    host: "herdr",
    hasBaseId: true,
  });
  expect(resolveAgentBrand("codex-rex")).toEqual({
    base: "codex",
    host: "rex",
    hasBaseId: true,
  });
  expect(resolveAgentBrand("pi-herdr")).toEqual({ base: "pi", host: "herdr", hasBaseId: true });
  expect(resolveAgentBrand("omp-rex")).toEqual({ base: "omp", host: "rex", hasBaseId: true });
  expect(resolveAgentBrand("herdr")).toEqual({ base: undefined, host: "herdr", hasBaseId: false });
  expect(resolveAgentBrand("rex")).toEqual({ base: undefined, host: "rex", hasBaseId: false });
  expect(resolveAgentBrand("custom-herdr")).toEqual({
    base: undefined,
    host: "herdr",
    hasBaseId: true,
  });
  expect(parseAgentHost("agy-herdr-2")).toEqual({ baseId: "agy", host: "herdr" });
  expect(parseAgentHost("agy-herdr2")).toEqual({ baseId: "agy", host: "herdr" });
  expect(resolveAgentBrand("agy-herdr2")).toEqual({
    base: "antigravity",
    host: "herdr",
    hasBaseId: true,
  });
});

test("agentDisplayName appends Herdr/Rex host labels without duplicating existing host text", () => {
  expect(agentDisplayName({ id: "agy-herdr", name: "Antigravity" })).toBe("Antigravity · Herdr");
  expect(agentDisplayName({ id: "agy-rex", name: "Antigravity" })).toBe("Antigravity · Rex");
  expect(agentDisplayName({ id: "claude-herdr", name: "Claude" })).toBe("Claude · Herdr");
  expect(agentDisplayName({ id: "codex-rex", name: "Codex" })).toBe("Codex · Rex");
  expect(agentDisplayName({ id: "agy-herdr", name: "AGY (Herdr)" })).toBe("AGY (Herdr)");
  expect(agentDisplayName({ id: "herdr", name: "herdr" })).toBe("herdr");
  expect(agentDisplayName({ id: "agy-acp", name: "Antigravity" })).toBe("Antigravity");
  expect(agentDisplayName({ id: "pi", name: "pi" })).toBe("pi");
  expect(agentDisplayName({ id: "omp", name: "Oh My Pi" })).toBe("Oh My Pi");
});

test("vendorForModel resolves model makers from families, ids, and routed paths", () => {
  expect(vendorForModel("gemini-4-neon", "gemini-4")).toBe("google");
  expect(vendorForModel("gemini-pro-orchestrator-neon", "")).toBe("google");
  expect(vendorForModel("claude-opus-5-5", "claude-opus")).toBe("anthropic");
  expect(vendorForModel("gpt-6-mini", "gpt")).toBe("openai");
  expect(vendorForModel("o5-mini")).toBe("openai");
  expect(vendorForModel("deepseek-v4-pro")).toBe("deepseek");
  expect(vendorForModel("qwen-4-coder")).toBe("alibaba");
  expect(vendorForModel("kimi-k3")).toBe("moonshot");
  expect(vendorForModel("minimax-m3")).toBe("minimax");
  expect(vendorForModel("glm-5")).toBe("zhipu");
  expect(vendorForModel("grok-4")).toBe("xai");
  expect(vendorForModel("doubao-2-pro")).toBe("bytedance");
  expect(vendorForModel("anthropic/claude-sonnet-5-5")).toBe("anthropic");
  expect(vendorForModel("openrouter/anthropic/claude-sonnet-4")).toBe("anthropic");
  expect(vendorForModel("openrouter/anthropic/custom-model")).toBe("anthropic");
  expect(vendorForModel("openrouter/custom-model")).toBe("openrouter");
  expect(vendorForModel("custom-local-model")).toBeUndefined();
});

test("stripTint removes template-tint classes while keeping size and layout utilities", () => {
  expect(stripTint()).toBe("size-4 shrink-0");
  expect(stripTint("size-4 tint-muted-foreground shrink-0")).toBe("size-4 shrink-0");
  expect(stripTint("size-5 tint-foreground shrink-0")).toBe("size-5 shrink-0");
  expect(stripTint("tint-foreground")).toBe("size-4 shrink-0");
});
