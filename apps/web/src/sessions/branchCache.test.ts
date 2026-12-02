import { create, toBinary } from "@bufbuild/protobuf";
import { BranchSchema } from "@vandra/app";
import { expect, it, vi } from "vitest";
import { askBranch, knownBranch, maxWaiting } from "./branchCache.ts";

const answer = (name: string) => toBinary(BranchSchema, create(BranchSchema, { name }));

// Many branch asks must not take the Node's query slots from a person
// waiting on another query.
it("asks one branch at a time and shares an ask already waiting", async () => {
  const pending: PromiseWithResolvers<Uint8Array>[] = [];
  const query = vi.fn(() => {
    const p = Promise.withResolvers<Uint8Array>();
    pending.push(p);
    return p.promise;
  });
  const client = { query };
  const asks = ["/work/a", "/work/b", "/work/c", "/work/b"].map((p) => askBranch(client, p));
  for (const name of ["main", "", "topic"]) {
    await vi.waitFor(() => expect(pending).toHaveLength(1));
    pending.shift()!.resolve(answer(name));
  }
  expect(await Promise.all(asks)).toEqual(["main", "", "topic", ""]);
  expect(query).toHaveBeenCalledTimes(3);
  expect(knownBranch(client, "/work/c")).toBe("topic");
});

it("bounds the asks waiting for each Node", async () => {
  const query = vi.fn(() => new Promise<Uint8Array>(() => {}));
  const client = { query };
  const asks = Array.from({ length: maxWaiting + 1 }, (_, i) => askBranch(client, `/work/${i}`));
  await expect(askBranch(client, "/work/over")).rejects.toThrow();
  expect(query).toHaveBeenCalledTimes(1);
  void asks;
});
