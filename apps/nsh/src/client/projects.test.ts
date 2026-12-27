import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { WorktreesSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { ProjectClient } from "./projects.ts";

test("changing projects drops stale checkout results and keeps bounded project subscriptions", async () => {
  let active = 0;
  let peak = 0;
  const replies: ((value: Uint8Array) => void)[] = [];
  const remote = {
    mirror: () => {
      active++;
      peak = Math.max(peak, active);
      return {
        close: () => {
          active--;
        },
      };
    },
    ...answering(() => new Promise<Uint8Array>((resolve) => replies.push(resolve))),
  } as unknown as Remote;
  const client = new ProjectClient();
  client.attach(remote, "synthetic-node");
  client.select(true, "/synthetic/first");
  client.select(true, "/synthetic/second");
  expect(replies).toHaveLength(1);
  replies[0](
    toBinary(
      WorktreesSchema,
      create(WorktreesSchema, { checkouts: [{ path: "/synthetic/first" }] }),
    ),
  );
  await new Promise<void>((resolve) => setTimeout(resolve, 0));
  expect(client.snapshot.worktrees).toBeUndefined();
  expect(replies).toHaveLength(2);
  replies[1](
    toBinary(
      WorktreesSchema,
      create(WorktreesSchema, { checkouts: [{ path: "/synthetic/second" }] }),
    ),
  );
  await new Promise<void>((resolve) => setTimeout(resolve, 0));
  expect(client.snapshot.worktrees?.checkouts[0].path).toBe("/synthetic/second");
  expect(peak).toBe(2);
  client.select(false);
  expect(active).toBe(0);
});
