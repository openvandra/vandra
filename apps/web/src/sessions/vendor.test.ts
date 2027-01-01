import { expect, it } from "vitest";
import { vendorForAgent, vendorForModel, vendorForProvider } from "./vendor.ts";

it("maps catalog providers and agents to their vendors", () => {
  expect(vendorForProvider("alibaba")).toBe("alibaba");
  expect(vendorForProvider("amazon")).toBe("amazon");
  expect(vendorForProvider("anthropic")).toBe("anthropic");
  expect(vendorForProvider("claude")).toBe("anthropic");
  expect(vendorForProvider("bytedance")).toBe("bytedance");
  expect(vendorForProvider("deepseek")).toBe("deepseek");
  expect(vendorForProvider("google")).toBe("google");
  expect(vendorForProvider("minimax")).toBe("minimax");
  expect(vendorForProvider("moonshot")).toBe("moonshot");
  expect(vendorForProvider("openai")).toBe("openai");
  expect(vendorForProvider("openrouter")).toBe("openrouter");
  expect(vendorForProvider("xai")).toBe("xai");
  expect(vendorForProvider("zhipu")).toBe("zhipu");
  expect(vendorForProvider("endpoint")).toBeUndefined();
  expect(vendorForProvider(undefined)).toBeUndefined();

  expect(vendorForAgent("claude")).toBe("anthropic");
  expect(vendorForAgent("codex")).toBe("openai");
  expect(vendorForAgent("agy")).toBe("google");
  expect(vendorForAgent("agy-acp")).toBe("google");
  expect(vendorForAgent("pi")).toBeUndefined();
});

it("resolves model makers from catalog families and model ids", () => {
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
  expect(vendorForModel("custom-local-model")).toBeUndefined();
});
