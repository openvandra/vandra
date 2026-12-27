import { create, toBinary } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import { SHARED, SharedSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { NetworkSettingsClient } from "./network-settings.ts";
import { SharingClient } from "./sharing.ts";
import { COMMAND_TIMEOUT_MS } from "./timeout.ts";

for (const action of ["pairing:allow:one", "review:deny:one"]) {
  test(`${action} retries only the original decision or lets the user abandon it`, async () => {
    const clock = installFakeClock();
    const first = createBlackholeRemote();
    const next = createBlackholeRemote();
    const allow = action.startsWith("pairing:");
    const client = allow ? new NetworkSettingsClient() : new SharingClient();
    const decide = (choice: boolean) =>
      client instanceof SharingClient
        ? client.answer("one", choice)
        : client.answerPairing("one", choice);
    const recovery = () => client.snapshot.recoveries?.find((item) => item.action === action);
    const epoch = Uint8Array.of(1);
    try {
      client.attach(first.remote, "a");
      const initial = decide(allow).catch((e) => e);
      await clock.advance(COMMAND_TIMEOUT_MS);
      expect((await initial) instanceof Uncertain).toBe(true);
      client.attach(undefined, "a");
      client.attach(next.remote, "a");
      const original = first.calls[0]!;
      next.setOutcome(original.id!, { state: "pending", epoch });
      expect(recovery()?.status).toBe("unchecked");
      await recovery()!
        .check()
        .catch(() => {});
      expect(recovery()?.status).toBe("pending");
      expect(recovery()!.abandon()).toBe(false);
      await expect(recovery()!.retry()).rejects.toThrow();
      next.setOutcome(original.id!, { state: "unknown", epoch });
      await recovery()!
        .check()
        .catch(() => {});
      expect(next.outcomeQueries).toEqual([original.id, original.id]);
      expect(next.calls).toHaveLength(0);

      const choice = recovery()!;
      expect(choice.status).toBe("missing");
      const retry = choice.retry().catch((e) => e);
      const duplicate = choice.retry().catch((e) => e);
      const opposite = decide(!allow).catch((e) => e);
      await clock.advance(0);
      expect(first.calls).toHaveLength(1);
      expect(next.calls).toHaveLength(1);
      expect(next.calls[0]!.name).toBe(original.name);
      expect(next.calls[0]!.data).toEqual(original.data);
      expect((await duplicate) instanceof Error).toBe(true);
      expect((await opposite) instanceof Error).toBe(true);

      await clock.advance(COMMAND_TIMEOUT_MS);
      await retry;
      await recovery()!
        .check()
        .catch(() => {});
      expect(recovery()?.status).toBe("missing");
      expect(choice.abandon()).toBe(false);
      expect(recovery()!.abandon()).toBe(true);
      expect(recovery()).toBeUndefined();
      expect(next.calls).toHaveLength(1);
      const changed = decide(!allow);
      expect(next.calls).toHaveLength(2);
      expect(next.calls[1]!.data).not.toEqual(original.data);
      next.calls[1]!.resolve({ accepted: true });
      await changed;
      expect(client.snapshot.commands.get("one")?.phase).toBe("accepted");
    } finally {
      client.attach(undefined);
      clock.restore();
    }
  });
}

test("redeeming an invitation without a command ID needs an explicit single retry", async () => {
  const client = new SharingClient();
  const node = createBlackholeRemote();
  let saves = 0;
  try {
    client.attach(node.remote, "a");
    await expect(
      client.redeem("invite", async () => {
        if (++saves === 1) throw new Uncertain(new Uint8Array(), "No reply");
        return "invite";
      }),
    ).rejects.toThrow();
    client.attach(undefined, "a");
    client.attach(node.remote, "a");
    const choice = client.snapshot.recoveries?.find((item) => item.action === "join:invite");
    expect(choice?.status).toBe("no-id");
    expect(saves).toBe(1);
    const retry = choice!.retry();
    await expect(choice!.retry()).rejects.toThrow();
    await retry;
    expect(node.outcomeQueries).toHaveLength(0);
    expect(saves).toBe(2);
    expect(client.snapshot.recoveries ?? []).toHaveLength(0);
  } finally {
    client.attach();
  }
});

test("a saved invitation mirrored before the lost reply needs no retry", async () => {
  const clock = installFakeClock();
  const client = new SharingClient();
  const node = createBlackholeRemote();
  try {
    client.attach(node.remote, "a");
    client.select(true);
    const first = client.redeem("01", () => new Promise<string>(() => {})).catch((e) => e);
    node.say(SHARED, [
      { id: "01", data: toBinary(SharedSchema, create(SharedSchema, { id: Uint8Array.of(1) })) },
    ]);
    await clock.advance(30000);
    expect(await first).toBe("01");
    expect(client.snapshot.recoveries ?? []).toHaveLength(0);
  } finally {
    client.attach();
    clock.restore();
  }
});
