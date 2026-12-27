import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import {
  API,
  CreateInviteSchema,
  declared,
  ItemSchema,
  ReachSchema,
  ShareInvitationSchema,
  ShareLevel,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { SharingClient } from "./sharing.ts";
import { COMMAND_TIMEOUT_MS, READ_TIMEOUT_MS } from "./timeout.ts";

const accepted = {
  accepted: true,
  result: toBinary(
    ShareInvitationSchema,
    create(ShareInvitationSchema, { token: Uint8Array.of(7) }),
  ),
};

function fixture() {
  const clock = installFakeClock();
  const bh = createBlackholeRemote({
    allow: [declared(API.relayList).name],
    answer: async () => new Uint8Array(),
  });
  const sharing = new SharingClient();
  const connect = (node: string) =>
    sharing.attach(bh.remote, node, create(ReachSchema), `https://${node}.example`);
  connect("a");
  const choice = () => sharing.snapshot.recoveries?.find((item) => item.action === "create:s");
  const start = async (noId = false) => {
    const items = [create(ItemSchema, { id: "one", kind: { case: "user", value: {} } })];
    const work = sharing
      .create("s", "Earlier selection", items, {
        level: ShareLevel.VIEW,
        scope: { kind: "pick", ids: ["one"] },
        review: false,
        expiresMs: BigInt(Date.now() + 86400000),
      })
      .catch((cause) => cause);
    await clock.advance(0);
    items.length = 0;
    if (noId) bh.calls[0]!.reject(new Uncertain(new Uint8Array(), "No ID"));
    else await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await work) instanceof Uncertain).toBe(true);
    expect(bh.calls).toHaveLength(1);
  };
  const close = () => {
    sharing.attach();
    clock.restore();
  };
  return { bh, sharing, connect, choice, start, clock, close };
}

test("a missing share command can be retried once on its original Node and returns its link", async () => {
  const { bh, sharing, connect, choice, start, clock, close } = fixture();
  try {
    await start();
    sharing.attach(undefined, "a");
    connect("a");
    await sharing.checkCreated("s").catch(() => {});
    expect(choice()?.status).toBe("missing");
    const old = choice()!;
    connect("b");
    expect(choice()).toBeUndefined();
    expect(old.abandon()).toBe(false);
    connect("a");
    const found = choice()!;
    expect(found.status).toBe("missing");
    expect(bh.calls).toHaveLength(1);
    const second = found.retry();
    const duplicate = found.retry().catch((e) => e);
    await clock.advance(0);
    expect(bh.calls).toHaveLength(2);
    expect((await duplicate) instanceof Error).toBe(true);
    const first = fromBinary(CreateInviteSchema, bh.calls[0]!.data!);
    const retry = fromBinary(CreateInviteSchema, bh.calls[1]!.data!);
    expect(retry.scope).toEqual(first.scope);
    expect(retry.title).toBe(first.title);
    expect(retry.expiresMs).toBe(first.expiresMs);
    bh.calls[1]!.resolve(accepted);
    expect(await second).toContain("https://a.example/#/share/");
    expect(sharing.unconfirmed("s")).toBe(false);
  } finally {
    close();
  }
});

test("a pending share and a timed out lookup cannot be abandoned or retried", async () => {
  const { bh, sharing, choice, start, clock, close } = fixture();
  try {
    await start();
    bh.setOutcome("default", { state: "pending", epoch: Uint8Array.of(1) });
    await sharing.checkCreated("s").catch(() => {});
    sharing.abandonCreated("s");
    expect(sharing.unconfirmed("s")).toBe(true);
    expect(choice()?.status).toBe("pending");
    bh.hold("outcome");
    const check = choice()!
      .check()
      .catch(() => {});
    expect(choice()?.status).toBe("checking");
    await clock.advance(READ_TIMEOUT_MS);
    await check;
    expect(choice()?.status).toBe("failed");
    expect(choice()!.abandon()).toBe(false);
    await expect(choice()!.retry()).rejects.toThrow();
    expect(bh.calls.filter((call) => call.kind === "command")).toHaveLength(1);
  } finally {
    close();
  }
});

test("a share without an ID can be abandoned after reconnecting without sending", async () => {
  const { bh, sharing, connect, choice, start, close } = fixture();
  try {
    await start(true);
    const old = choice();
    sharing.attach(undefined, "a");
    expect(old?.abandon()).toBe(false);
    connect("a");
    expect(choice()?.status).toBe("no-id");
    expect(choice()!.abandon()).toBe(true);
    expect(sharing.unconfirmed("s")).toBe(false);
    expect(bh.calls).toHaveLength(1);
    expect(bh.outcomeQueries).toHaveLength(0);
  } finally {
    close();
  }
});

test("a late share link supersedes an earlier no-record answer", async () => {
  const { bh, sharing, choice, start, clock, close } = fixture();
  try {
    await start();
    await sharing.checkCreated("s").catch(() => {});
    const old = choice();
    bh.calls[0]!.resolve(accepted);
    await clock.advance(0);
    expect(old?.abandon()).toBe(false);
    await expect(old!.retry()).rejects.toThrow();
    expect(await sharing.checkCreated("s")).toContain("https://a.example/#/share/");
    expect(bh.calls).toHaveLength(1);
  } finally {
    close();
  }
});
