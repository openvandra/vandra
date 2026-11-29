import { expect, it } from "vitest";
import {
  allChosen,
  choseAll,
  listedModels,
  matching,
  maxChosen,
  toggled,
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
