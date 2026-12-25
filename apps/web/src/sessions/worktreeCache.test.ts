import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { CheckoutSchema, WorktreesSchema } from "@vandra/app";
import { expect, it, vi } from "vitest";
import { askWorktrees, knownPaths, knownWorktrees } from "./worktreeCache.ts";

const answer = (branch: string) =>
  toBinary(
    WorktreesSchema,
    create(WorktreesSchema, {
      checkouts: [create(CheckoutSchema, { path: "/work/orchard", branch })],
    }),
  );

it("keeps a Node's last answer for a path, and keeps it when asking again fails", async () => {
  const query = vi.fn().mockResolvedValueOnce(answer("main"));
  const client = { query } as unknown as Remote;
  expect(knownWorktrees(client, "/work/orchard")).toBeUndefined();
  await askWorktrees(client, "/work/orchard");
  expect(knownWorktrees(client, "/work/orchard")?.checkouts[0]?.branch).toBe("main");
  query.mockRejectedValueOnce(new Error("Synthetic lost connection"));
  await expect(askWorktrees(client, "/work/orchard")).rejects.toThrow();
  expect(knownWorktrees(client, "/work/orchard")?.checkouts[0]?.branch).toBe("main");
  expect(knownWorktrees({} as Remote, "/work/orchard")).toBeUndefined();
});

it("forgets the least recently asked path past its bound", async () => {
  const client = { query: vi.fn().mockResolvedValue(answer("main")) } as unknown as Remote;
  for (let i = 0; i <= knownPaths; i++) await askWorktrees(client, `/work/p${i}`);
  expect(knownWorktrees(client, "/work/p0")).toBeUndefined();
  expect(knownWorktrees(client, "/work/p1")).toBeDefined();
  expect(knownWorktrees(client, `/work/p${knownPaths}`)).toBeDefined();
});
