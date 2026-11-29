import { create } from "@bufbuild/protobuf";
import { CheckoutSchema, WorktreesSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { ownBranches } from "./useBranches.ts";

const worktrees = (checkouts: ReturnType<typeof create<typeof CheckoutSchema>>[]) =>
  create(WorktreesSchema, { checkouts });

it("keeps only the branch of each project's own checkout", () => {
  const checkout = (path: string, branch: string) => create(CheckoutSchema, { path, branch });
  const branches = ownBranches(
    ["/work/orchard", "/work/plain", "/work/missing", "/work/detached"],
    [
      worktrees([checkout("/data/worktrees/topic", "topic"), checkout("/work/orchard", "main")]),
      worktrees([]),
      undefined,
      worktrees([checkout("/work/detached", "")]),
    ],
  );
  expect([...branches]).toEqual([["/work/orchard", "main"]]);
});
