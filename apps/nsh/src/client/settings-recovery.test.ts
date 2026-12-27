import { create, toBinary } from "@bufbuild/protobuf";
import { InviteSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { NetworkSettingsClient } from "./network-settings.ts";
import { SharingClient } from "./sharing.ts";
import { COMMAND_TIMEOUT_MS } from "./timeout.ts";

test("checking after late acceptance reports the first write instead of sending another", async () => {
  const clock = installFakeClock();
  const bh = createBlackholeRemote();
  const sharing = new SharingClient();
  sharing.attach(bh.remote, "node");
  const write = () => sharing.revoke(Uint8Array.of(7)).catch((e) => e);
  try {
    const first = write();
    await clock.advance(COMMAND_TIMEOUT_MS);
    await first;
    bh.calls[0]!.resolve({ accepted: true, result: new Uint8Array() });
    await clock.advance(0);
    const check = write();
    expect(bh.calls).toHaveLength(1);
    expect(String(await check)).toContain("accepted");
  } finally {
    sharing.attach();
    clock.restore();
  }
});

test("reopening pairing recovers a checked invite without replacing it", async () => {
  const clock = installFakeClock();
  const bh = createBlackholeRemote();
  const settings = new NetworkSettingsClient();
  settings.attach(bh.remote, "node");
  try {
    settings.select("pair");
    await clock.advance(COMMAND_TIMEOUT_MS);
    const id = bh.calls[0]!.id!;
    bh.setOutcome(id, {
      state: "accepted",
      epoch: Uint8Array.of(1),
      digest: Uint8Array.of(2),
      result: toBinary(InviteSchema, create(InviteSchema, { reach: "example" })),
    });
    settings.select("pair");
    await clock.advance(0);
    settings.select("pair");
    expect(bh.calls).toHaveLength(1);
    expect(bh.outcomeQueries).toEqual([id]);
    expect(settings.snapshot.invite?.reach).toBe("example");
  } finally {
    settings.attach(undefined);
    clock.restore();
  }
});

test("dismissing a stalled pairing decision cannot release the opposite command", async () => {
  const clock = installFakeClock();
  const bh = createBlackholeRemote();
  const settings = new NetworkSettingsClient();
  settings.attach(bh.remote, "node");
  try {
    const first = settings.answerPairing("p", true).catch((e) => e);
    await clock.advance(COMMAND_TIMEOUT_MS);
    await first;
    settings.abandonPairing("p");
    const other = settings.answerPairing("p", false).catch((e) => e);
    expect(bh.calls).toHaveLength(1);
    expect((await other) instanceof Error).toBe(true);
  } finally {
    settings.attach(undefined);
    clock.restore();
  }
});
