import { expect, it } from "vitest";
import { modelLabel } from "./modelLabel.ts";

it("names models as their makers do, keeping ids it does not know", () => {
  expect(
    [
      "claude-opus-5-5",
      "claude-haiku-4-5-20251001",
      "claude-fable-5",
      "gpt-5.3-codex",
      "gpt-6.1-sol",
      "gpt-5",
      "claude-3-5-sonnet-20240620",
      "o3",
      "",
    ].map(modelLabel),
  ).toEqual([
    "Opus 5.5",
    "Haiku 4.5",
    "Fable 5",
    "GPT-5.3 Codex",
    "GPT-6.1 Sol",
    "GPT-5",
    "claude-3-5-sonnet-20240620",
    "o3",
    "",
  ]);
});
