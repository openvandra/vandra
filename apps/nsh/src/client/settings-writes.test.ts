import { Uncertain } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { createBlackholeRemote, installFakeClock } from "./blackhole-remote.ts";
import { ExitClient } from "./exits.ts";
import { NetworkSettingsClient } from "./network-settings.ts";
import { SharingClient } from "./sharing.ts";
import { COMMAND_TIMEOUT_MS, READ_TIMEOUT_MS } from "./timeout.ts";

for (const kind of ["review", "pairing"]) {
  test(`${kind} allows only one decision per request until a definitive refusal`, async () => {
    const clock = installFakeClock();
    const bh = createBlackholeRemote();
    const client = kind === "review" ? new SharingClient() : new NetworkSettingsClient();
    const decide = (allow: boolean) =>
      (client instanceof SharingClient
        ? client.answer("one", allow)
        : client.answerPairing("one", allow)
      ).catch((e) => e);
    client.attach(bh.remote, "a");
    try {
      const initial = decide(true);
      const other = decide(false);
      expect(bh.calls).toHaveLength(1);
      expect((await other) instanceof Error).toBe(true);
      await clock.advance(COMMAND_TIMEOUT_MS);
      expect((await initial) instanceof Uncertain).toBe(true);
      client.attach(bh.remote, "b");
      expect(client.snapshot.commands.size).toBe(0);
      client.attach(bh.remote, "a");
      const retry = decide(false);
      expect(bh.calls).toHaveLength(1);
      expect((await retry) instanceof Error).toBe(true);
      bh.setOutcome(bh.calls[0]!.id!, {
        state: "rejected",
        epoch: Uint8Array.of(1),
        digest: Uint8Array.of(2),
        code: "denied",
        message: "Refused",
      });
      if (client instanceof SharingClient) await client.check("one");
      else await client.checkPairing("one");
      const next = decide(false);
      expect(bh.calls).toHaveLength(2);
      bh.calls[1]!.resolve({ accepted: true });
      await next;
      expect(client.snapshot.commands.get("one")?.phase).toBe("accepted");
    } finally {
      client.attach(undefined);
      clock.restore();
    }
  });
}

for (const action of [
  "update:install",
  "password:save",
  "password:clear",
  "rename",
  "https",
  "lan",
  "joining:method",
  "exit:add",
  "exit:remove:e",
  "lending:participation",
  "lending:offer",
  "lending:revoke:01",
  "revoke:01",
  "remove:01",
]) {
  test(`${action} only repeats the original write on explicit confirmation after switching back`, async () => {
    const clock = installFakeClock();
    const bh = createBlackholeRemote();
    const network = new NetworkSettingsClient();
    const sharing = new SharingClient();
    const exits = new ExitClient();
    const clients = [network, sharing, exits];
    const attach = (node: string) => {
      for (const client of clients) client.attach(bh.remote, node);
    };
    const write = () => {
      switch (action) {
        case "update:install":
          return network.installUpdate(false);
        case "password:save":
          return network.password("synthetic");
        case "password:clear":
          return network.password("");
        case "rename":
          return network.rename("Synthetic");
        case "https":
          return network.https({ listen: ":8443", certFile: "cert", keyFile: "key" });
        case "lan":
          return network.lan(true);
        case "joining:method":
          return network.configureJoining("method", true, new Uint8Array(), {});
        case "exit:add":
          return exits.add("vandra-exit:CgA", []);
        case "exit:remove:e":
          return exits.remove("e");
        case "lending:participation":
          return exits.participation(true);
        case "lending:offer":
          return exits.offer([], 1n, "example");
        case "lending:revoke:01":
          return exits.revoke(Uint8Array.of(1));
        case "revoke:01":
          return sharing.revoke(Uint8Array.of(1));
        default:
          return sharing.remove(Uint8Array.of(1));
      }
    };
    try {
      attach("a");
      if (action === "joining:method") network.select("joining");
      const first = write().catch((e) => e);
      expect(bh.calls).toHaveLength(1);
      if (action === "update:install" || action === "revoke:01") {
        for (const client of clients) client.stopWaiting(action);
      } else await clock.advance(COMMAND_TIMEOUT_MS);
      await first;
      const choices = () => clients.flatMap((client) => client.snapshot.recoveries ?? []);
      attach("b");
      expect(choices()).toHaveLength(0);
      attach("a");
      await write().catch(() => {});
      expect(bh.calls).toHaveLength(1);
      expect(bh.outcomeQueries).toEqual([bh.calls[0]!.id]);
      expect(choices()).toHaveLength(1);
      const previous = choices()[0]!;
      expect(previous.action).toBe(action);
      expect(previous.status).toBe("missing");
      attach("b");
      await expect(previous.retry()).rejects.toThrow();
      expect(previous.abandon()).toBe(false);
      expect(bh.calls).toHaveLength(1);
      attach("a");
      await choices()[0]!.check();
      const choice = choices()[0]!;
      const retry = choice.retry().catch((e) => e);
      await expect(choice.retry()).rejects.toThrow();
      expect(bh.calls).toHaveLength(2);
      expect(bh.calls[1]!.data).toEqual(bh.calls[0]!.data);
      expect(bh.calls[1]!.name).toBe(bh.calls[0]!.name);
      bh.calls[1]!.resolve({ accepted: true, result: new Uint8Array() });
      await retry;
      expect(choices()).toHaveLength(0);
    } finally {
      for (const client of clients) client.attach(undefined);
      clock.restore();
    }
  });
}

test("an old password choice cannot bypass a pending, failed or timed out check, or a late acceptance", async () => {
  const clock = installFakeClock();
  const bh = createBlackholeRemote();
  const client = new NetworkSettingsClient();
  const choice = () => client.snapshot.recoveries?.[0];
  client.attach(bh.remote, "one");
  try {
    const first = client.password("").catch((e) => e);
    client.attach(undefined, "one");
    await clock.advance(COMMAND_TIMEOUT_MS);
    expect((await first) instanceof Uncertain).toBe(true);
    client.attach(bh.remote, "one");
    await client.password("different").catch(() => {});
    const old = choice();
    expect(old?.status).toBe("missing");
    bh.setOutcome("default", { state: "pending", epoch: Uint8Array.of(1) });
    await old!.check();
    expect(choice()?.status).toBe("pending");
    expect(old!.abandon()).toBe(false);
    await expect(old!.retry()).rejects.toThrow();
    bh.hold("outcome");
    for (const timeout of [false, true]) {
      const checking = choice()!
        .check()
        .catch(() => {});
      expect(choice()?.status).toBe("checking");
      await expect(old!.retry()).rejects.toThrow();
      if (timeout) await clock.advance(READ_TIMEOUT_MS);
      else bh.calls[bh.calls.length - 1]!.reject(new Error("offline"));
      await checking;
      expect(choice()?.status).toBe("failed");
      expect(choice()!.abandon()).toBe(false);
      await expect(choice()!.retry()).rejects.toThrow();
    }
    bh.allow("outcome");
    bh.setOutcome("default", { state: "unknown", epoch: Uint8Array.of(1) });
    await choice()!.check();
    const missing = choice()!;
    expect(missing.status).toBe("missing");
    bh.calls[0]!.resolve({ accepted: true, result: new Uint8Array() });
    await clock.advance(0);
    await expect(missing.retry()).rejects.toThrow();
    expect(choice()).toBeUndefined();
    expect(bh.calls.filter((call) => call.kind === "command")).toHaveLength(1);
  } finally {
    client.attach(undefined);
    clock.restore();
  }
});

test("giving up a missing pairing code never creates one on navigation or reconnect", async () => {
  const clock = installFakeClock();
  const bh = createBlackholeRemote();
  const client = new NetworkSettingsClient();
  client.attach(bh.remote, "one");
  try {
    client.select("pair");
    await clock.advance(COMMAND_TIMEOUT_MS);
    client.select("add");
    await clock.advance(0);
    const missing = client.snapshot.recoveries?.[0];
    expect(missing?.status).toBe("missing");
    expect(missing!.abandon()).toBe(true);
    client.select("pair");
    client.attach(bh.remote, "one");
    expect(bh.calls.filter((call) => call.kind === "command")).toHaveLength(1);
    const next = client.refresh().catch((e) => e);
    expect(bh.calls.filter((call) => call.kind === "command")).toHaveLength(2);
    await clock.advance(COMMAND_TIMEOUT_MS);
    await next;
  } finally {
    client.attach(undefined);
    clock.restore();
  }
});
