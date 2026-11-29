import { expect, it } from "vitest";
import { worktreeName } from "./worktreeName.ts";

it("names a worktree by the minute, and the next free count where that is taken", () => {
  const at = new Date(2026, 10, 17, 0, 9);
  expect(worktreeName(at, new Set())).toBe("vandra/1117-0009");
  expect(worktreeName(at, new Set(["vandra/1117-0009", "vandra/1117-0009-2"]))).toBe(
    "vandra/1117-0009-3",
  );
});
