import { create, fromBinary } from "@bufbuild/protobuf";
import {
  type CommandOutcome,
  type PendingCommand,
  type Remote,
  Uncertain,
} from "@openvandra/keywire/state";
import { SendMessageSchema, SentMessageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { hex, Outbox, type OutboxStorage } from "./outbox.ts";

function fixture() {
  let raw: string | null = null;
  let fail = false;
  const storage: OutboxStorage = {
    read: async () => raw,
    write: async (value) => {
      if (fail) throw new Error("Synthetic storage failure");
      raw = value;
    },
  };
  let watcher: Parameters<Remote["watchPending"]>[0] = () => {};
  const calls: {
    command: PendingCommand;
    resolve: (out: CommandOutcome) => void;
    reject: (error: Error) => void;
  }[] = [];
  const withdrawn: string[] = [];
  const remote = {
    resume: (command: PendingCommand) =>
      new Promise<CommandOutcome>((resolve, reject) =>
        calls.push({ command: { ...command }, resolve, reject }),
      ),
    watchPending: (fn: typeof watcher) => {
      watcher = fn;
      return () => {};
    },
    withdraw: (id: Uint8Array) => {
      withdrawn.push(hex(id));
      calls.find((c) => hex(c.command.id) === hex(id))?.reject(new Error("Withdrawn"));
    },
  };
  return {
    storage,
    remote,
    calls,
    withdrawn,
    fail: () => {
      fail = true;
    },
    stamp: (pending: PendingCommand[]) => watcher(pending),
    raw: () => raw,
  };
}
const tick = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

test("restart resumes the same command and epoch; only a durable Node message settles it", async () => {
  const f = fixture();
  const first = new Outbox(f.remote, f.storage, "synthetic-device", () => {});
  await first.start();
  await first.send("session", "hello");
  const pending = { ...f.calls[0].command, epoch: new Uint8Array(16).fill(3) };
  await f.stamp([pending]);
  expect(first.list()[0].status).toBe("pending");
  first.close();
  const second = new Outbox(f.remote, f.storage, "synthetic-device", () => {});
  await second.start();
  expect(hex(f.calls[1].command.id)).toBe(hex(pending.id));
  expect(f.calls[1].command.epoch).toEqual(pending.epoch);
  f.calls[1].resolve({ accepted: true });
  await tick();
  expect(second.list()[0].status).toBe("accepted");
  const sentId = fromBinary(SendMessageSchema, pending.payload).sentId;
  await second.settle("session", [create(SentMessageSchema, { sender: "another-device", sentId })]);
  expect(second.list().length).toBe(1);
  await second.settle("session", [
    create(SentMessageSchema, { sender: "synthetic-device", sentId }),
  ]);
  expect(second.list()).toEqual([]);
  second.close();
});

test("uncertainty preserves the message and checking never allocates a new command id", async () => {
  const f = fixture();
  const box = new Outbox(f.remote, f.storage, "device", () => {});
  await box.start();
  await box.send("session", "do this once");
  const id = f.calls[0].command.id;
  f.calls[0].reject(new Uncertain(id, "synthetic lost outcome"));
  await tick();
  expect(box.list()[0].status).toBe("uncertain");
  await box.check(hex(id));
  expect(hex(f.calls[1].command.id)).toBe(hex(id));
  await box.dismiss(hex(id));
  expect(box.list()).toEqual([]);
  box.close();
});

test("failed persistence prevents submission and withdraws before an unstored epoch can send", async () => {
  const f = fixture();
  const box = new Outbox(f.remote, f.storage, "device", () => {});
  await box.start();
  await box.send("session", "first");
  f.fail();
  let rejected = false;
  try {
    await box.send("session", "never sent");
  } catch {
    rejected = true;
  }
  expect(rejected).toBe(true);
  expect(f.calls.length).toBe(1);
  try {
    await f.stamp([{ ...f.calls[0].command, epoch: new Uint8Array(16).fill(1) }]);
  } catch {}
  expect(f.withdrawn).toEqual([hex(f.calls[0].command.id)]);
  box.close();
});

test("old pending commands wait for review and storage is bounded", async () => {
  const f = fixture();
  const first = new Outbox(
    f.remote,
    f.storage,
    "device",
    () => {},
    () => 1,
  );
  await first.start();
  await first.send("session", "old");
  first.close();
  const restored = new Outbox(
    f.remote,
    f.storage,
    "device",
    () => {},
    () => 2 * 86400000,
  );
  await restored.start();
  expect(restored.list()[0].status).toBe("stale");
  expect(f.calls.length).toBe(1);
  for (let i = 0; i < 7; i++) await restored.send("session", "queued");
  let rejected = false;
  try {
    await restored.send("session", "overflow");
  } catch {
    rejected = true;
  }
  expect(rejected).toBe(true);
  restored.close();
});

test("uploaded attachment references survive restart with the same command", async () => {
  const f = fixture();
  const first = new Outbox(f.remote, f.storage, "device", () => {});
  await first.start();
  await first.send("session", "", [{ blob: "upload/synthetic", name: "example.txt" }]);
  const payload = f.calls[0].command.payload;
  first.close();
  const second = new Outbox(f.remote, f.storage, "device", () => {});
  await second.start();
  expect(f.calls[1].command.payload).toEqual(payload);
  expect(fromBinary(SendMessageSchema, payload).attachments[0].blob).toBe("upload/synthetic");
  second.close();
});

test("steering intent survives a restart without changing command identity", async () => {
  const f = fixture();
  const first = new Outbox(f.remote, f.storage, "device", () => {});
  await first.start();
  await first.send("session", "Synthetic steering message", [], true);
  const before = f.calls[0].command;
  expect(fromBinary(SendMessageSchema, before.payload).steer).toBe(true);
  first.close();
  const restored = new Outbox(f.remote, f.storage, "device", () => {});
  await restored.start();
  expect(hex(f.calls[1].command.id)).toBe(hex(before.id));
  expect(fromBinary(SendMessageSchema, f.calls[1].command.payload).steer).toBe(true);
  restored.close();
});

test("one image send keeps file references through acceptance and unknown outcomes", async () => {
  const f = fixture();
  const box = new Outbox(f.remote, f.storage, "device", () => {});
  await box.start();
  const files = [{ name: "sample.png", blob: "upload/example" }];
  await box.send("session", "", files);
  f.calls[0].reject(new Uncertain(f.calls[0].command.id, "unknown"));
  await tick();
  expect(box.list()[0].status).toBe("uncertain");
  expect(box.list()[0]).toMatchObject({ attachments: files });
  box.close();
  const restored = new Outbox(f.remote, f.storage, "device", () => {});
  await restored.start();
  expect(f.calls).toHaveLength(1);
  expect(restored.list()[0]).toMatchObject({ attachments: files });
  await restored.check(hex(f.calls[0].command.id));
  f.calls[1].resolve({ accepted: true });
  await tick();
  expect(restored.list()[0].status).toBe("accepted");
  expect(restored.list()[0]).toMatchObject({ attachments: files });
  restored.close();
});
