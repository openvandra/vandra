import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  AddWorktreeSchema,
  CheckoutSchema,
  ListWorktreesSchema,
  WorktreesSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { containingCheckout, type WorktreeAttempt, WorktreeClient } from "./worktrees.ts";

test("a subdirectory belongs to its closest checkout on a directory boundary", () => {
  const checkouts = ["/repo", "/repo/work", "D:\\repo\\work\\"].map((path) =>
    create(CheckoutSchema, { path }),
  );
  expect(containingCheckout("/repo/work/src", checkouts)).toBe(checkouts[1]);
  expect(containingCheckout("/repo/workshop", checkouts)).toBe(checkouts[0]);
  expect(containingCheckout("D:\\repo\\work\\src", checkouts)).toBe(checkouts[2]);
  expect(containingCheckout("/repos/work", checkouts)).toBeUndefined();
});

function node(branch: string) {
  const waiting = new Map<string, () => void>();
  const remote = {
    ...answering(async (_name, args) => {
      const { path } = fromBinary(ListWorktreesSchema, args);
      await new Promise<void>((resolve) => waiting.set(path, resolve));
      if (path === "/broken") throw new Error("Synthetic failure");
      return toBinary(
        WorktreesSchema,
        create(WorktreesSchema, {
          checkouts: [
            { path, branch },
            { path: "/gone", branch: "gone", gone: true },
          ],
          branches: ["other"],
          main: "main",
        }),
      );
    }),
  } as unknown as Remote;
  const settle = async (path: string) => {
    waiting.get(path)!();
    await new Promise((resolve) => setTimeout(resolve, 5));
  };
  return { remote, settle };
}

test("a late answer for another project is let go, and a failed one says why", async () => {
  const { remote, settle } = node("feature");
  const client = new WorktreeClient();
  client.attach(remote, "a");
  void client.select("/first");
  void client.select("/second");
  await settle("/second");
  await settle("/first");
  expect(client.snapshot.path).toBe("/second");
  expect(client.snapshot.checkouts.map((entry) => entry.path)).toEqual(["/second"]);
  expect(client.snapshot.branches).toEqual(["main", "feature", "other"]);
  void client.select("/broken");
  await settle("/broken");
  expect(client.snapshot.error.includes("Synthetic failure")).toBe(true);
});

test("a reconnection keeps the checkouts in sight, and another Node's never do", async () => {
  const first = node("feature");
  const client = new WorktreeClient();
  client.attach(first.remote, "a");
  void client.select("/first");
  await first.settle("/first");
  client.attach(undefined);
  client.attach(first.remote, "a");
  expect(client.snapshot.checkouts.length).toBe(1);
  client.attach(node("elsewhere").remote, "b");
  expect(client.snapshot.checkouts.length).toBe(0);
});

// losing is a Node that adds worktrees and whose answers to that are lost.
function losing(options: { partial?: boolean; unlisted?: number; incomplete?: number } = {}) {
  const made: string[] = [];
  let added = 0;
  let unlisted = options.unlisted ?? 0;
  let incomplete = options.incomplete ?? 0;
  const remote = {
    ...answering(async (name, args) => {
      if (name !== "worktree.list") {
        added++;
        made.push(fromBinary(AddWorktreeSchema, args).branch);
        throw new Uncertain(new Uint8Array(16), "Synthetic lost link");
      }
      if (added && unlisted-- > 0) throw new Error("Synthetic lost link");
      const missing = added > 0 && incomplete-- > 0;
      return toBinary(
        WorktreesSchema,
        create(WorktreesSchema, {
          checkouts: [
            { path: "/app", branch: "open" },
            ...(missing ? [] : made).map((branch) => ({ path: `/new/${branch}`, branch })),
          ],
          branches: missing && incomplete > 0 ? made : [],
          main: "main",
          partial: missing || options.partial,
        }),
      );
    }),
  } as unknown as Remote;
  const client = new WorktreeClient();
  client.attach(remote, "a");
  return { client, added: () => added };
}
const failure = (work: Promise<unknown>) =>
  work.then(
    () => "",
    (cause) => String(cause),
  );

test("a rejected command cannot claim a competing checkout on this send or the next", async () => {
  const client = new WorktreeClient();
  const attempt: WorktreeAttempt = { branch: "synthetic-topic" };
  let listings = 0;
  let commands = 0;
  const remote = answering(async (name) => {
    if (name === "worktree.list") {
      listings++;
      const other = { path: "/synthetic/other", branch: attempt.branch };
      const list = create(WorktreesSchema, { checkouts: commands ? [other] : [] });
      return toBinary(WorktreesSchema, list);
    }
    commands++;
    throw new Failure("invalid", "Synthetic branch conflict");
  });
  client.attach(remote as unknown as Remote, "synthetic-node");
  const make = () => client.make("/synthetic/project", attempt, "synthetic-base", true);
  expect(await failure(make())).toContain("Synthetic branch conflict");
  expect(listings).toBe(1);
  expect(attempt.before).toBeUndefined();
  expect(await failure(make())).toContain("already exists");
  expect(commands).toBe(1);
  expect(attempt.path).toBeUndefined();
  expect(attempt.unproven).toBeUndefined();
});

test("a worktree whose answer was lost is looked for, not made again", async () => {
  const { client, added } = losing({ unlisted: 1 });
  const attempt: WorktreeAttempt = { branch: "mine" };
  const lost = await failure(client.make("/app", attempt, "main", true));
  expect(lost.includes("did not say")).toBe(true);
  expect(await client.make("/app", attempt, "main", true)).toBe("/new/mine");
  expect(attempt.unproven).toBe(true);
  expect(added()).toBe(1);
});

test("partial checks with and without the branch keep the same generated attempt", async () => {
  const { client, added } = losing({ incomplete: 2 });
  const attempt: WorktreeAttempt = { branch: "generated" };
  const make = () => client.make("/app", attempt, "main", false);
  expect(await failure(make())).toContain("incomplete");
  const before = attempt.before;
  expect(await failure(make())).toContain("incomplete");
  expect(attempt.before).toBe(before);
  expect(await make()).toBe("/new/generated");
  expect(added()).toBe(1);
});

test("a branch there before, or not surely this message's, is never taken up", async () => {
  const { client, added } = losing({ partial: true });
  const taken = await failure(client.make("/app", { branch: "open" }, "main", true));
  expect(taken.includes("already exists")).toBe(true);
  expect(added()).toBe(0);
  const unsure = await failure(client.make("/app", { branch: "mine" }, "main", true));
  expect(unsure.includes("not surely")).toBe(true);
  expect(added()).toBe(1);
});

test("a worktree git cannot read is told from a link that was lost", async () => {
  const failing = (code: string) => {
    const client = new WorktreeClient();
    const remote = answering(async () => {
      throw new Failure(code, "Synthetic failure");
    });
    client.attach(remote as unknown as Remote, "a");
    return client;
  };
  expect(await failing("failed").whole("session")).toBe("unread");
  expect(await failure(failing("unreachable").whole("session"))).toContain("Synthetic failure");
});
