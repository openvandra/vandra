import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import type { RemoteState } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { hex } from "./outbox.ts";
import { reconnectEndpoint } from "./reconnect.ts";
import { install, machine } from "./resume-machines.ts";
import { toldOn } from "./told-mirror.ts";

test("closing cancels the sole in-flight retry and stops watching", async () => {
  let notify: (state: RemoteState) => void = () => {};
  let unwatched = false;
  let signal: AbortSignal | undefined;
  const remote = {
    state: "waiting" as RemoteState,
    watch: (fn: typeof notify) => {
      notify = fn;
      fn("waiting");
      return () => {
        unwatched = true;
      };
    },
  };
  const stop = reconnectEndpoint(
    {
      connect: async (_url, _key, cancellation) => {
        signal = cancellation;
        await new Promise<void>((resolve) =>
          cancellation?.addEventListener("abort", () => resolve(), { once: true }),
        );
      },
    },
    remote,
    "ws://127.0.0.1:7878/ws",
    new Uint8Array(32),
  );
  notify("waiting");
  notify("waiting");
  await new Promise((resolve) => setTimeout(resolve, 550));
  expect(signal?.aborted).toBe(false);
  stop();
  expect(signal?.aborted).toBe(true);
  expect(unwatched).toBe(true);
});

test("stops dialing the saved entry URL once the entry Node leaves the roster", async () => {
  const genesis = machine(1, { s1: "Genesis" });
  const beta = machine(2, { s2: "Beta" });
  const machines = [genesis, beta];
  let connects = 0;
  const cluster = install(machines);
  Object.assign(cluster.device, {
    url: "ws://127.0.0.1:7878/ws",
    client: () => ({
      watch: () => () => {},
      connect: async () => {
        connects++;
      },
      close: () => {},
    }),
  });
  const client = new NativeClient(memoryDeviceStore());
  try {
    const restoring = client.restore();
    while (!cluster.connections.length) await toldOn();
    cluster.connections[0]!.tell();
    await restoring;
    await toldOn();
    expect(client.snapshot.machines.map((m) => m.node)).toEqual([hex(genesis.key), hex(beta.key)]);
    // Removing the paired entry (e.g. genesis) Node drops it from the UI and stops
    // reconnecting to its saved URL.
    machines.shift();
    cluster.roster();
    expect(client.snapshot.machines.map((m) => m.node)).toEqual([hex(beta.key)]);
    expect(client.snapshot.nodeId).toBe(hex(beta.key));
    const afterRemoval = connects;
    await new Promise((resolve) => setTimeout(resolve, 700));
    expect(connects).toBe(afterRemoval);
  } finally {
    await client.close();
    cluster.restore();
  }
});
