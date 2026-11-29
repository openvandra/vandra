import { expect, it } from "vitest";
import { inNewWorktree, lastChoices } from "./lastChoices.ts";

const started = (model: string, cwd: string, createdMs: number, parent = "", checkout = "") => ({
  agent: "claude",
  provider: "",
  model,
  effort: "",
  permission: "full",
  cwd,
  checkout,
  createdMs: BigInt(createdMs),
  parent,
});

it("follows the project's latest conversation, then the latest anywhere, never an agent's", () => {
  const sessions = [
    started("old-here", "/w/shop", 1),
    started("worktree-here", "/n/wt/x", 2, "", "/w/shop"),
    started("elsewhere", "/w/blog", 3),
    started("agents-own", "/w/shop", 4, "parent-id"),
  ];
  expect(lastChoices(sessions, "/w/shop").map((u) => u.model)).toEqual([
    "worktree-here",
    "old-here",
    "elsewhere",
  ]);
  expect(lastChoices(sessions, null)[0]?.model).toBe("elsewhere");
});

it("starts in a new worktree where the project's latest conversation ran in one", () => {
  const inMain = started("", "/w/shop/api", 1, "", "/w/shop");
  const inWorktree = started("", "/n/wt/x", 2, "", "/w/shop");
  const agents = started("", "/w/shop", 3, "parent-id", "/w/shop");
  expect(inNewWorktree([inMain, inWorktree, agents], "/w/shop")).toBe(true);
  expect(inNewWorktree([inMain, agents], "/w/shop")).toBe(false);
  expect(inNewWorktree([inWorktree], null)).toBe(false);
});

it("starts a machine with no conversations as the Network's latest did", () => {
  const elsewhere = [started("there-old", "/w/a", 1), started("there-new", "/w/b", 5)];
  expect(lastChoices([], "/w/shop", elsewhere)[0]?.model).toBe("there-new");
  // The machine's own come first, however old.
  expect(lastChoices([started("here", "/w/c", 0)], null, elsewhere)[0]?.model).toBe("here");
});
