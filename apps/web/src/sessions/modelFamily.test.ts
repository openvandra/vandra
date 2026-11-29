import { expect, test } from "vitest";
import { familyHeading } from "./modelFamily.ts";

test("names a family by its slug, acronyms and brands as they are written", () => {
  expect(familyHeading("claude-opus")).toBe("Claude Opus");
  expect(familyHeading("gpt-codex")).toBe("GPT Codex");
  expect(familyHeading("deepseek-flash")).toBe("DeepSeek Flash");
  expect(familyHeading("gpt-oss")).toBe("GPT OSS");
  expect(familyHeading("qwen3-vl")).toBe("Qwen3 VL");
});
