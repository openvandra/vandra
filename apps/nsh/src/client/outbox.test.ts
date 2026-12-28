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

import { receipt } from "../a2ui/receipt.ts";
import { A2uiReplyController } from "../a2ui/reply.ts";

test("card restarts keep one durable write, and repeated rejected retries release the old slot", async () => {
  const f = fixture();
  const start = () => new Outbox(f.remote, f.storage, "device", () => {});
  const card = "call:surface";
  const old = start();
  await old.start();
  await old.send("session", "Selected: West", [], false, receipt(card), [], true);
  old.close();
  const box = start();
  await box.start();
  const ctrl = new A2uiReplyController();
  const recover = () => ctrl.reconcile("key", false, box.list(), card);
  const send = async (text: string, id: string, replace?: readonly string[]) => {
    await box.send("session", text, [], false, id, replace, true);
    return "persisted" as const;
  };
  recover();
  expect(ctrl.get("key")?.status).toBe("sending");
  expect(ctrl.submit("key", "West", "Selected: West", send, card)).toBe(false);
  for (let i = 0; i < 10; i++) {
    f.calls.at(-1)!.resolve({ accepted: false, message: "Try again" } as CommandOutcome);
    await tick();
    recover();
    expect(ctrl.get("key")?.status).toBe("failed");
    expect(ctrl.retry("key", send)).toBe(true);
    expect(ctrl.retry("key", send)).toBe(false);
    await tick();
    expect(box.list().length).toBe(1);
  }
  f.calls.at(-1)!.reject(new Error("Disconnected"));
  await tick();
  ctrl.dispose();
  const restored = new A2uiReplyController();
  restored.reconcile("key", false, box.list(), card);
  expect(restored.get("key")?.status).toBe("uncertain");
  expect(restored.retry("key", send)).toBe(false);
  expect(restored.edit("key")).toBe(false);
  restored.dispose();
  box.close();
});

test("retry replaces a rejected write in one durable snapshot even when its view closes", async () => {
  const f = fixture();
  const box = new Outbox(f.remote, f.storage, "device", () => {});
  await box.start();
  const card = "call:report";
  await box.send("session", "Selected: Go", [], false, receipt(card), [], true);
  f.calls[0].resolve({ accepted: false, message: "Rejected" } as CommandOutcome);
  await tick();
  for (let i = 0; i < 7; i++) await box.send("other", String(i));
  const old = box.list()[0];
  const c = new A2uiReplyController();
  c.reconcile("key", false, box.list(), card);
  const send = async (text: string, id: string, replace?: readonly string[]) => {
    await box.send("session", text, [], false, id, replace, true);
    return "persisted" as const;
  };
  expect(c.retry("key", send)).toBe(true);
  c.dispose();
  await tick();
  expect(box.list().length).toBe(8);
  expect(box.list().some((row) => row.id === old.id)).toBe(false);
  expect(box.list().find((row) => row.session === "session")?.status).toBe("pending");
  expect(JSON.parse(f.raw()!).length).toBe(8);
  expect(f.calls.length).toBe(9);
  box.close();
});
test("dismissing an uncertain card releases one of eight slots and its lock", async () => {
  const f = fixture();
  const box = new Outbox(f.remote, f.storage, "device", () => {});
  const c = new A2uiReplyController();
  await box.start();
  await box.send("session", "Selected: Go", [], false, receipt("card"), [], true);
  f.calls[0].reject(new Error("offline"));
  await tick();
  for (let i = 0; i < 7; i++) await box.send("other", String(i));
  c.reconcile("card", false, box.list());
  expect(c.get("card")?.status).toBe("uncertain");
  await box.dismiss(box.list()[0].id);
  c.reconcile("card", false, box.list());
  await box.send("other", "one more");
  expect(box.list().length).toBe(8);
  expect(c.get("card")).toBeUndefined();
  c.dispose();
  box.close();
});

test("a failed retry write leaves the previous rejection on disk and in the card", async () => {
  const f = fixture();
  const box = new Outbox(f.remote, f.storage, "device", () => {});
  await box.start();
  await box.send("session", "Selected: Go", [], false, receipt("card"), [], true);
  f.calls[0].resolve({ accepted: false, message: "Rejected" } as CommandOutcome);
  await tick();
  const before = f.raw();
  const old = box.list()[0];
  const ctrl = new A2uiReplyController();
  ctrl.reconcile("card", false, [old]);
  f.fail();
  ctrl.retry("card", (text, id, replace) =>
    box.send("session", text, [], false, id, replace, true),
  );
  await tick();
  expect(f.raw()).toBe(before);
  expect(box.list()[0]).toEqual(old);
  expect(ctrl.get("card")?.failedWrite).toBe(old.id);
  expect(f.calls.length).toBe(1);
  ctrl.dispose();
  box.close();
});

import { outboxRow } from "../views/outbox-row.ts";

test("a normal rejected write with a matching ui id stays editable after restart", async () => {
  const f = fixture();
  const box = new Outbox(f.remote, f.storage, "device", () => {});
  await box.start();
  const sentId = receipt("card");
  await box.send("session", "Just a note", [], false, sentId);
  f.calls[0].resolve({ accepted: false, message: "Rejected" } as CommandOutcome);
  await tick();
  const saved = Outbox.saved(f.raw());
  const putBack = () => {};
  const row = outboxRow(saved[0], { check: () => {}, dismiss: () => {}, putBack });
  expect(row.onPutBack).toBe(putBack);
  expect(row.key).toBe(sentId);
  const ctrl = new A2uiReplyController();
  ctrl.reconcile("card", false, saved);
  expect(ctrl.get("card")).toBeUndefined();
  ctrl.dispose();
  box.close();
});

test("card retries cannot replace an ordinary rejection even on an exact tag match", async () => {
  const f = fixture();
  const box = new Outbox(f.remote, f.storage, "device", () => {});
  await box.start();
  await box.send("s", "Ordinary", [], false, receipt("a"));
  f.calls[0].resolve({ accepted: false, message: "Rejected" } as CommandOutcome);
  await tick();
  const old = f.raw();
  const retry = box.send("s", "West", [], false, receipt("a"), [box.list()[0].id], true);
  expect(await retry.then(() => "sent", String)).toContain("unrelated");
  expect(f.raw()).toBe(old);
  expect(f.calls.length).toBe(1);
  const invalid = JSON.parse(old!);
  invalid[0].cardReply = "true";
  expect(() => Outbox.saved(JSON.stringify(invalid))).toThrow();
  box.close();
});
