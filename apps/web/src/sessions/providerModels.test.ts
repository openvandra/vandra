import { expect, it } from "vitest";
import {
  addCustomModelIds,
  allChosen,
  choseAll,
  isModelPicked,
  listedModels,
  matching,
  maxChosen,
  pickAllModels,
  toggled,
  toggleModel,
} from "./providerModels.ts";

const anthropic = "anthropic.messages";
const openai = "openai.responses";
const list = { [anthropic]: ["claude-a", "shared"], [openai]: ["gpt-x", "shared"] };
const none = {};

it("lists the chosen first, then what each dialect lists, once, through the dialects that list it", () => {
  const models = listedModels(list, { [anthropic]: ["typed-in"], [openai]: ["gpt-x"] }, [
    anthropic,
    openai,
  ]);
  expect(models).toEqual([
    { id: "typed-in", dialects: [anthropic, openai] },
    { id: "gpt-x", dialects: [openai] },
    { id: "claude-a", dialects: [anthropic] },
    { id: "shared", dialects: [anthropic, openai] },
  ]);
  // Offered through a dialect that does not list it, it stays switchable there.
  expect(listedModels(list, { [openai]: ["claude-a"] }, [anthropic, openai])[0]).toEqual({
    id: "claude-a",
    dialects: [anthropic, openai],
  });
  // A dialect the provider is no longer used through offers nothing.
  expect(listedModels(list, none, [openai]).map((m) => m.id)).toEqual(["gpt-x", "shared"]);
});

it("finds a model by any words of its id", () => {
  expect(matching(listedModels(list, none, [anthropic]), "CLAUDE a").map((m) => m.id)).toEqual([
    "claude-a",
  ]);
});

it("chooses for one dialect at a time, never past the Node's limit", () => {
  expect(toggled(none, openai, "shared")).toEqual({ [openai]: ["shared"] });
  const full = { [anthropic]: Array.from({ length: maxChosen }, (_, i) => `m${i}`) };
  expect(toggled(full, anthropic, "one-more")).toBe(full);
  expect(toggled(full, openai, "one-more")[openai]).toEqual(["one-more"]);
});

it("chooses all of a list up to the Node's limit, and clears only that list", () => {
  const many = Array.from({ length: maxChosen + 5 }, (_, i) => `m${i}`);
  const some = { [anthropic]: ["kept"], [openai]: ["other"] };
  const all = choseAll(some, anthropic, many, true);
  expect(all[anthropic]).toEqual(["kept", ...many.slice(0, maxChosen - 1)]);
  expect(all[openai]).toEqual(["other"]);
  expect(allChosen(all, anthropic, many)).toBe(true);
  expect(choseAll(all, anthropic, many, false)[anthropic]).toEqual(["kept"]);
  expect(allChosen(some, anthropic, ["kept", "m0"])).toBe(false);
  expect(allChosen(some, anthropic, [])).toBe(false);
});

it("toggles a model across all its supported dialects and parses comma-separated custom ids", () => {
  const models = listedModels(list, none, [anthropic, openai]);
  const shared = models.find((m) => m.id === "shared")!;
  const on = toggleModel(none, shared);
  expect(isModelPicked(on, shared)).toBe(true);
  expect(on[anthropic]).toEqual(["shared"]);
  expect(on[openai]).toEqual(["shared"]);
  const off = toggleModel(on, shared);
  expect(isModelPicked(off, shared)).toBe(false);

  const allPicked = pickAllModels(none, models, true);
  expect(allPicked[anthropic]).toEqual(["claude-a", "shared"]);
  expect(allPicked[openai]).toEqual(["gpt-x", "shared"]);

  const custom = addCustomModelIds(none, "custom-1, custom-2\ncustom-3", [anthropic, openai]);
  expect(custom[anthropic]).toEqual(["custom-1", "custom-2", "custom-3"]);
  expect(custom[openai]).toEqual(["custom-1", "custom-2", "custom-3"]);
});
