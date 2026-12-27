import { type Remote, Uncertain } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { SessionCreation } from "./creation.ts";

test("unknown creation survives reconnect and cannot issue a duplicate", async () => {
  let sent = 0;
  let settled = false;
  const remote = {
    command: async () => {
      sent++;
      throw new Uncertain(new Uint8Array(16).fill(1), "Synthetic lost outcome");
    },
    outcome: async () => ({ state: settled ? "accepted" : "unknown" }),
  } as unknown as Remote;
  const client = new SessionCreation();
  client.attach(remote, "synthetic-node");
  await expect(client.create("/synthetic", "fake", {})).rejects.toThrow();
  const id = client.snapshot.session;
  client.attach();
  client.attach(remote, "synthetic-node");
  await expect(client.create("/synthetic", "fake", {})).rejects.toThrow();
  expect(sent).toBe(1);
  expect(await client.check()).toBeUndefined();
  expect(client.snapshot.command?.phase).toBe("uncertain");
  settled = true;
  expect(await client.check()).toBe(id);
  expect(sent).toBe(1);
});

test("rejected creation permits a fresh explicit intent", async () => {
  let accepted = false;
  const remote = {
    command: async () => ({ accepted, message: "Synthetic rejection" }),
  } as unknown as Remote;
  const client = new SessionCreation();
  client.attach(remote, "synthetic-node");
  await expect(client.create("/synthetic", "fake", {})).rejects.toThrow();
  const rejected = client.snapshot.session;
  accepted = true;
  const id = await client.create("/synthetic", "fake", {});
  expect(id === rejected).toBe(false);
  expect(client.snapshot.command?.phase).toBe("accepted");
});
