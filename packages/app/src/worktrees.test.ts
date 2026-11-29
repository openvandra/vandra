import { Failure, type Remote } from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { expect, test, vi } from "vitest";
import {
  AddWorktreeSchema,
  addWorktree,
  CheckoutSchema,
  ListWorktreesSchema,
  listWorktrees,
  WorktreesSchema,
} from "./index.ts";

test("worktrees query sends the directory and preserves checkout order, gone and partial facts", async () => {
  const result = create(WorktreesSchema, {
    checkouts: [
      { path: "/work/orchard", branch: "main" },
      { path: "/work/linked", branch: "topic" },
      { path: "/work/gone", gone: true },
    ],
    partial: true,
  });
  const query = vi.fn().mockResolvedValue(toBinary(WorktreesSchema, result));
  expect(await listWorktrees({ query } as unknown as Remote, "/work/orchard")).toEqual(result);
  expect(query).toHaveBeenCalledWith("worktrees", expect.any(Uint8Array));
  expect(fromBinary(ListWorktreesSchema, query.mock.calls[0]![1])).toMatchObject({
    path: "/work/orchard",
  });
});
test("worktrees query preserves an empty result and the Node's rejection", async () => {
  const query = vi.fn().mockResolvedValue(toBinary(WorktreesSchema, create(WorktreesSchema)));
  const client = { query } as unknown as Remote;
  expect((await listWorktrees(client, "/work/plain")).checkouts).toEqual([]);
  const failure = new Failure("not_found", "Synthetic missing directory");
  query.mockRejectedValue(failure);
  await expect(listWorktrees(client, "/work/missing")).rejects.toBe(failure);
});

test("worktree.add sends the path and branch and returns the Node checkout", async () => {
  const result = create(CheckoutSchema, { path: "/data/worktrees/random", branch: "topic" });
  const query = vi.fn().mockResolvedValue(toBinary(CheckoutSchema, result));
  expect(await addWorktree({ query } as unknown as Remote, "/work/orchard", "topic")).toEqual(
    result,
  );
  expect(query).toHaveBeenCalledWith("worktree.add", expect.any(Uint8Array));
  expect(fromBinary(AddWorktreeSchema, query.mock.calls[0]![1])).toMatchObject({
    path: "/work/orchard",
    branch: "topic",
  });
  await addWorktree({ query } as unknown as Remote, "/work/orchard", "", { from: "main" });
  expect(fromBinary(AddWorktreeSchema, query.mock.calls[1]![1])).toMatchObject({
    branch: "",
    from: "main",
  });
  const failure = new Failure("invalid", "Branch already exists");
  query.mockRejectedValue(failure);
  await expect(addWorktree({ query } as unknown as Remote, "/work/orchard", "topic")).rejects.toBe(
    failure,
  );
});
