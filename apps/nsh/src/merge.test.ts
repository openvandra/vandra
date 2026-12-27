import { create, toBinary } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import { API, declared, LanSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./client/blackhole-remote.ts";
import { HELD_FILE_BYTES } from "./client/files.ts";
import { NetworkSettingsClient } from "./client/network-settings.ts";
import { COMMAND_TIMEOUT_MS, commandWithin, withSignal } from "./client/timeout.ts";
import { conversationOps } from "./conversation-ops.ts";

test("a queued upload starts in its original scope after navigation", () => {
  let scope = "net/node/second";
  const ops = conversationOps(
    () => scope,
    () => false,
  );
  const file = { name: "video.bin", size: HELD_FILE_BYTES + 1 } as never;
  const transfer = ops.uploading.start([file], "net/node/first");
  transfer.upload.sent("video.bin", 0.4);
  expect(ops.uploading.shown()).toBeUndefined();
  scope = "net/node/first";
  expect(ops.uploading.shown()?.percent).toBe(40);
  transfer.done();
  expect(ops.uploading.shown()).toBeUndefined();
});

test("a late security setting reply cannot overwrite a newer confirmed choice", async () => {
  const clock = installFakeClock();
  const settings = new NetworkSettingsClient();
  try {
    const bh = createBlackholeRemote();
    settings.attach(bh.remote, "node");
    const first = settings.lan(true).catch((e) => e);
    await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await first) instanceof Uncertain).toBe(true);
    bh.setOutcome(bh.calls[0]!.id!, {
      state: "accepted",
      epoch: Uint8Array.of(1),
      digest: Uint8Array.of(2),
    });
    const check = settings.lan(false).catch((e) => e);
    expect(bh.calls.length).toBe(1);
    expect(String(await check)).toContain("accepted");
    const second = settings.lan(false);
    const reply = (enabled: boolean) => ({
      accepted: true,
      result: toBinary(LanSchema, create(LanSchema, { enabled })),
    });
    bh.calls[1]!.resolve(reply(false));
    await second;
    expect(settings.snapshot.lan?.enabled).toBe(false);
    bh.calls[0]!.resolve(reply(true));
    await clock.advance(1);
    expect(settings.snapshot.lan?.enabled).toBe(false);
  } finally {
    settings.attach(undefined);
    clock.restore();
  }
});

test("cancelling a sent write preserves its wire ID and cannot imply rejection", async () => {
  const bh = createBlackholeRemote();
  const ac = new AbortController();
  const result = commandWithin(
    (sig) => withSignal(bh.remote, sig).command(declared(API.deviceRevoke).name, new Uint8Array()),
    { remote: bh.remote, signal: ac.signal },
  ).catch((e) => e);
  ac.abort();
  const cause = await result;
  expect(cause instanceof Uncertain).toBe(true);
  expect(cause.id).toEqual(bh.calls[0]!.id);
  expect(bh.pendingCount()).toBe(0);
  expect(bh.calls.length).toBe(1);
});

test("a stalled update releases its own button and never resends", async () => {
  const clock = installFakeClock();
  const settings = new NetworkSettingsClient();
  try {
    const bh = createBlackholeRemote();
    settings.attach(bh.remote, "node");
    const install = settings.installUpdate(false).catch((e) => e);
    await clock.advance(COMMAND_TIMEOUT_MS);
    expect(settings.snapshot.pendingActions.has("update:install")).toBe(true);
    await clock.advance(120_000);
    expect(settings.snapshot.pendingActions.has("update:install")).toBe(false);
    expect((await install) instanceof Uncertain).toBe(true);
    expect(bh.pendingCount()).toBe(0);
    expect(bh.calls.length).toBe(1);
  } finally {
    settings.attach(undefined);
    clock.restore();
  }
});
