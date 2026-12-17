import {
  type CommandOutcome,
  Failure,
  type PendingCommand,
  type RemoteState,
  Uncertain,
} from "@bowl42/keywire/state";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  decodeQueue,
  ItemSchema,
  QueueIndexSchema,
  SendMessageSchema,
  SentMessage_State,
  SentMessageSchema,
} from "@vandra/app";
import { afterEach, expect, it, vi } from "vitest";
import { conversation } from "../sessions/model.ts";
import { pendingUnsent, settledSentIds, unsentEntry } from "../sessions/unsent.ts";
import {
  answerWaitMs,
  failedCode,
  fullCode,
  KeptCommands,
  maxKeptFileBytes,
  maxTries,
  maxUploadTries,
  staleAfterMs,
  takenForMs,
} from "./keptCommands.ts";
import { OUTBOX, transaction } from "./storage.ts";
import { storage } from "./storageFixture.ts";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const message = (
  text: string,
  more: { sentId?: string; steer?: boolean; sessionId?: string } = {},
) => toBinary(SendMessageSchema, create(SendMessageSchema, { sessionId: "s1", text, ...more }));

// texts are the texts of the messages sent, in the order sent.
const texts = (sent: { payload?: Uint8Array }[]) =>
  sent.map((s) => fromBinary(SendMessageSchema, s.payload!).text);

const fakeTimers = () =>
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });

// A client whose commands wait until answered by hand.
function client(onSend: () => void = () => {}) {
  const sent: {
    name: string;
    id: Uint8Array | undefined;
    payload?: Uint8Array;
    answer: (o: CommandOutcome) => void;
    fail: (err: unknown) => void;
  }[] = [];
  const pending = new Map<string, PendingCommand>();
  const watchers = new Set<(pending: PendingCommand[]) => void | Promise<void>>();
  const states = new Set<(state: RemoteState) => void>();
  let state: RemoteState = "waiting";
  const tell = (s: RemoteState) => {
    state = s;
    for (const f of [...states]) f(s);
  };
  const notify = async () => {
    for (const watcher of watchers) await watcher(structuredClone([...pending.values()]));
  };
  return {
    sent,
    // link tells the watchers the client is linked again.
    link: () => {
      tell("waiting");
      tell("connected");
    },
    watch: (f: (state: RemoteState) => void) => {
      states.add(f);
      f(state);
      return () => {
        states.delete(f);
      };
    },
    withdraw: vi.fn(),
    watchPending: (watcher: (pending: PendingCommand[]) => void | Promise<void>) => {
      watchers.add(watcher);
      return () => {
        watchers.delete(watcher);
      };
    },
    resume: async (p: PendingCommand, opts: { signal?: AbortSignal } = {}) => {
      pending.set(String(p.id), { ...p, epoch: new Uint8Array(16).fill(7) });
      await notify();
      onSend();
      return new Promise<CommandOutcome>((answer, fail) => {
        const end = () => {
          pending.delete(String(p.id));
          void notify();
        };
        // Aborted once sent, as keywire does, its outcome is unknown.
        opts.signal?.addEventListener("abort", () => {
          end();
          fail(new Uncertain(p.id, "aborted after it was sent"));
        });
        sent.push({
          name: p.name,
          id: p.id,
          payload: p.payload,
          answer: (out) => {
            end();
            answer(out);
          },
          fail: (err) => {
            end();
            fail(err);
          },
        });
      });
    },
    command: (name: string, _payload?: Uint8Array) =>
      new Promise<CommandOutcome>((answer, fail) =>
        sent.push({ name, id: undefined, answer, fail }),
      ),
  };
}

const settle = () => new Promise((r) => setTimeout(r, 0));

it("keeps a message until the Node takes it, sent again under its id after a restart", async () => {
  storage();
  const before = client();
  const one = new KeptCommands("n", "device", before);
  await one.start(() => {});
  void one.command("session.send", message("hi"));
  await settle();
  expect(one.unsent()).toMatchObject([{ session: "s1", text: "hi", stale: false }]);
  // The page goes away unanswered; the next one sends it again.
  const after = client();
  const two = new KeptCommands("n", "device", after);
  await two.start(() => {});
  await settle();
  expect(after.sent).toHaveLength(1);
  expect(after.sent[0]!.id).toEqual(before.sent[0]!.id);
  after.sent[0]!.answer({ accepted: true });
  await settle();
  expect(two.unsent()).toEqual([]);
  const third = client();
  await new KeptCommands("n", "device", third).start(() => {});
  expect(third.sent).toHaveLength(0);
});

it("lets what is not the user's own go straight through, unkept", async () => {
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  void kept.command("turn.cancel", new Uint8Array());
  await settle();
  expect(c.sent).toMatchObject([{ name: "turn.cancel", id: undefined }]);
  expect(kept.unsent()).toEqual([]);
});

it("waits to be asked to send what is too old, and keeps why the Node refused one", async () => {
  storage();
  let now = 1_000;
  const first = client();
  const one = new KeptCommands("n", "device", first, () => now);
  await one.start(() => {});
  void one.command("session.send", message("old"));
  await settle();
  now += staleAfterMs;
  const c = client();
  const two = new KeptCommands("n", "device", c, () => now);
  await two.start(() => {});
  expect(c.sent).toHaveLength(0);
  expect(two.unsent()).toMatchObject([{ text: "old", stale: true }]);
  two.send(two.unsent()[0]!.id);
  await settle();
  expect(c.sent[0]!.id).toEqual(first.sent[0]!.id);
  c.sent[0]!.answer({ accepted: false, code: "not_found", message: "no such session" });
  await settle();
  expect(two.unsent()).toMatchObject([{ text: "old", rejected: "no such session" }]);
  // Sent again, it is a new command: the Node keeps its answer to the old.
  two.send(two.unsent()[0]!.id);
  await settle();
  expect(c.sent[1]!.id).not.toEqual(c.sent[0]!.id);
});

it("lets a message go when removed, and stops sending it", async () => {
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  void kept.command("session.send", message("no"));
  await settle();
  kept.remove(kept.unsent()[0]!.id);
  await settle();
  expect(c.withdraw).toHaveBeenCalledWith(c.sent[0]!.id);
  expect(kept.unsent()).toEqual([]);
  const next = client();
  await new KeptCommands("n", "device", next).start(() => {});
  expect(next.sent).toHaveLength(0);
});

it("keeps each Node's messages to it", async () => {
  storage();
  const kept = new KeptCommands("a", "device", client());
  await kept.start(() => {});
  void kept.command("session.send", message("for a"));
  await settle();
  const other = client();
  await new KeptCommands("b", "device", other).start(() => {});
  expect(other.sent).toHaveLength(0);
});

it("keeps every message at once, and sends them one at a time in order", async () => {
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  const first = kept.command("session.send", message("one"));
  const second = kept.command("session.send", message("two"));
  await settle();
  expect(kept.unsent().map((u) => u.text)).toEqual(["one", "two"]);
  expect(c.sent).toHaveLength(1);
  c.sent[0]!.answer({ accepted: true });
  await settle();
  expect(c.sent).toHaveLength(2);
  // Let go before its turn, it is never sent.
  const third = kept.command("session.send", message("three"));
  kept.remove(kept.unsent().find((u) => u.text === "three")!.id);
  c.sent[1]!.answer({ accepted: true });
  expect(await first).toEqual({ accepted: true });
  expect(await second).toEqual({ accepted: true });
  expect(await third).toMatchObject({ code: "withdrawn" });
  expect(c.sent).toHaveLength(2);
});

it("stores a command's outcome epoch before it is sent", async () => {
  const db = storage();
  const epoch = new Uint8Array(16).fill(7);
  const sent = vi.fn(() => {
    const rows = [...db.stores.get("outbox")!.values()] as PendingCommand[];
    expect(rows).toHaveLength(1);
    expect(rows[0]!.epoch).toEqual(epoch);
  });
  const remote = client(sent);
  const kept = new KeptCommands("n", "device", remote);
  await kept.start(() => {});
  const result = kept.command("session.send", message("hi"));
  await settle();
  expect(sent).toHaveBeenCalledOnce();
  remote.sent[0]!.answer({ accepted: true });
  await result;
  kept.close();
});

// An upload that fails until let through, as with no link to the Node.
function uploads() {
  let through = false;
  const done: Uint8Array[] = [];
  return {
    done,
    letThrough: () => {
      through = true;
    },
    upload: async (data: Blob) => {
      if (!through) throw Object.assign(new Error("not connected"), { code: "unreachable" });
      done.push(new Uint8Array(await data.arrayBuffer()));
      return `upload/${done.length}`;
    },
  };
}

it("takes a message with files at once, uploading them after, across a restart", async () => {
  storage();
  const before = client();
  const offline = uploads();
  const one = new KeptCommands("n", "device", before, Date.now, offline.upload);
  await one.start(() => {});
  void one.sendMessage(
    "s1",
    "look",
    [
      { name: "a.txt", at: 0, blob: "upload/kept" },
      { name: "b.txt", at: 4, data: new Blob([Uint8Array.of(9)]) },
    ],
    false,
  );
  await settle();
  // Shown as sent before its file is uploaded, which waits for a link.
  expect(one.unsent()).toMatchObject([
    { text: "look", attachments: [{ name: "a.txt" }], waiting: [{ name: "b.txt" }] },
  ]);
  expect(before.sent).toHaveLength(0);
  one.close();
  const after = client();
  const online = uploads();
  online.letThrough();
  const two = new KeptCommands("n", "device", after, Date.now, online.upload);
  await two.start(() => {});
  await settle();
  await vi.waitFor(() => expect(after.sent).toHaveLength(1));
  expect(online.done).toEqual([Uint8Array.of(9)]);
  const sent = fromBinary(SendMessageSchema, (await storedPayload())!);
  expect(sent.attachments.map((f) => [f.blob, f.name, f.at])).toEqual([
    ["upload/kept", "a.txt", 0],
    ["upload/1", "b.txt", 4],
  ]);
});

it("holds a file past what it keeps in memory only, asking for it again after a restart", async () => {
  storage();
  const before = client();
  const one = new KeptCommands("n", "device", before, Date.now, uploads().upload);
  await one.start(() => {});
  const big = {
    size: maxKeptFileBytes + 1,
    arrayBuffer: () => Promise.reject(new Error("read whole")),
  } as Blob;
  void one.sendMessage("s1", "x", [{ name: "big.iso", at: 0, data: big }]);
  await settle();
  expect(one.unsent()).toMatchObject([{ text: "x", waiting: [{ name: "big.iso", data: big }] }]);
  const stored = (await transaction([OUTBOX], "readonly", (tx) =>
    tx.objectStore(OUTBOX).getAll(),
  )) as { files: { data?: Blob }[] }[];
  expect(stored[0]?.files[0]?.data).toBeUndefined();
  one.close();
  const after = client();
  const online = uploads();
  online.letThrough();
  const two = new KeptCommands("n", "device", after, Date.now, online.upload);
  await two.start(() => {});
  await vi.waitFor(() =>
    expect(two.unsent()).toMatchObject([{ text: "x", code: "lost", rejected: "big.iso" }]),
  );
  expect(after.sent).toHaveLength(0);
});

it("stops uploading a message let go", async () => {
  storage();
  const c = client();
  const offline = uploads();
  const kept = new KeptCommands("n", "device", c, Date.now, offline.upload);
  await kept.start(() => {});
  const out = kept.sendMessage("s1", "y", [{ name: "f", at: 0, data: new Blob(["f"]) }]);
  await settle();
  kept.remove(kept.unsent()[0]!.id);
  offline.letThrough();
  c.link();
  expect(await out).toMatchObject({ code: "withdrawn" });
  expect(offline.done).toEqual([]);
  expect(c.sent).toHaveLength(0);
});

// storedPayload is the payload of the one command kept.
async function storedPayload() {
  const all = (await transaction([OUTBOX], "readonly", (tx) =>
    tx.objectStore(OUTBOX).getAll(),
  )) as {
    payload: Uint8Array;
  }[];
  return all[0]?.payload;
}

it("shows a message the Node took until the conversation shows it, and no longer", async () => {
  storage();
  const now = 1000;
  const c = client();
  const kept = new KeptCommands("n", "device", c, () => now);
  await kept.start(() => {});
  const shown = kept.command("session.send", message("hi", { sentId: "one" }));
  await settle();
  c.sent[0]!.answer({ accepted: true });
  expect(await shown).toEqual({ accepted: true });
  await settle();
  expect(kept.unsent()).toMatchObject([{ sentId: "one", taken: true, stale: false }]);
  // Taken, it is not kept for after a restart, nor sent again.
  const after = new KeptCommands("n", "device", client());
  await after.start(() => {});
  expect(after.unsent()).toEqual([]);
  kept.settle("s1", [create(SentMessageSchema, { sender: "device", sentId: "other" })]);
  expect(kept.unsent()).toHaveLength(1);
  kept.settle("s1", [create(SentMessageSchema, { sender: "device", sentId: "one" })]);
  expect(kept.unsent()).toEqual([]);
});

it("lets a taken message the conversation never shows go after a while, and says so", async () => {
  storage();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    let now = 1000;
    const c = client();
    const kept = new KeptCommands("n", "device", c, () => now);
    const changed = vi.fn();
    await kept.start(changed);
    void kept.command("session.send", message("lost", { sentId: "two" }));
    await vi.advanceTimersByTimeAsync(0);
    c.sent[0]!.answer({ accepted: true });
    await vi.advanceTimersByTimeAsync(0);
    expect(kept.unsent()).toMatchObject([{ taken: true }]);
    changed.mockClear();
    now += takenForMs;
    await vi.advanceTimersByTimeAsync(takenForMs);
    expect(changed).toHaveBeenCalled();
    expect(kept.unsent()).toEqual([]);
  } finally {
    vi.useRealTimers();
  }
});

it("keeps a steer until the Node reports its outcome", async () => {
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  void kept.command("session.send", message("now", { sentId: "one", steer: true }));
  await settle();
  c.sent[0]!.answer({ accepted: true });
  await settle();
  expect(kept.unsent()).toHaveLength(1);
  kept.settle("s1", [
    create(SentMessageSchema, {
      sender: "device",
      sentId: "one",
      state: SentMessage_State.STEERED,
      turn: "1",
    }),
  ]);
  expect(kept.unsent()).toEqual([]);
});

it("bounds retained copies and their expiry timer, and cancels it when settled or closed", async () => {
  storage();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    let now = 1000;
    const c = client();
    const kept = new KeptCommands("n", "device", c, () => now);
    await kept.start(() => {});
    for (let i = 0; i < 70; i++) {
      now++;
      const sent = kept.command("session.send", message(String(i), { sentId: String(i) }));
      await vi.advanceTimersByTimeAsync(0);
      c.sent[i]!.answer({ accepted: true });
      await sent;
    }
    expect(kept.unsent()).toHaveLength(64);
    expect(kept.unsent()[0]!.text).toBe("6");
    expect(vi.getTimerCount()).toBe(1);
    kept.settle(
      "s1",
      kept.unsent().map((u) => create(SentMessageSchema, { sender: "device", sentId: u.sentId })),
    );
    expect(vi.getTimerCount()).toBe(0);
    const sent = kept.command("session.send", message("last", { sentId: "last" }));
    await vi.advanceTimersByTimeAsync(0);
    c.sent[70]!.answer({ accepted: true });
    await sent;
    expect(vi.getTimerCount()).toBe(1);
    kept.close();
    expect(vi.getTimerCount()).toBe(0);
  } finally {
    vi.useRealTimers();
  }
});

it.each(["removed", "steered"])(
  "does not restore a queued copy %s by another device",
  async (action) => {
    storage();
    const c = client();
    const kept = new KeptCommands("n", "device", c);
    await kept.start(() => {});
    const sent = kept.command("session.send", message("original", { sentId: "sent" }));
    await settle();
    c.link(); // Reconnect while the conversation remains unmounted.
    c.sent[0]!.answer({ accepted: true });
    await sent;
    expect(pendingUnsent(kept.unsent(), "s1")).toHaveLength(1);
    // The sender is away: it never mirrors the accepted queue entry.
    // Its first snapshot is after another device removed it, or edited it
    // and sent it into the running turn, and the agent recorded that text.
    const queue = decodeQueue([
      {
        id: "index",
        data: toBinary(
          QueueIndexSchema,
          create(QueueIndexSchema, {
            sent: [
              {
                sentId: "sent",
                sender: "device",
                state: action === "removed" ? SentMessage_State.REMOVED : SentMessage_State.STEERED,
                turn: action === "steered" ? "1" : "",
              },
            ],
          }),
        ),
      },
    ]);
    const shown = settledSentIds(queue.sent, "device");
    expect(pendingUnsent(kept.unsent(), "s1", shown)).toEqual([]);
    kept.settle("s1", queue.sent);
    if (action === "steered") {
      const recorded = create(ItemSchema, {
        id: "recorded-user",
        kind: { case: "user", value: { text: "edited on another device" } },
      });
      const messages = [
        ...conversation([recorded], [], ""),
        ...pendingUnsent(kept.unsent(), "s1").map(unsentEntry),
      ];
      expect(messages).toMatchObject([{ id: "recorded-user", text: "edited on another device" }]);
      expect(messages).toHaveLength(1);
    }
    expect(kept.unsent()).toEqual([]);
    kept.close();
  },
);

it("remembers a Node message seen and removed before its acknowledgement arrives", async () => {
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  const sent = kept.command("session.send", message("original", { sentId: "sent" }));
  await settle();
  kept.settle("s1", [create(SentMessageSchema, { sender: "device", sentId: "sent" })]);
  kept.settle("s1", []);
  expect(kept.unsent()).toEqual([]);
  c.sent[0]!.answer({ accepted: true });
  await sent;
  expect(kept.unsent()).toEqual([]);
  kept.close();
});

it("isolates colliding sent ids by authenticated sender and session", async () => {
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  const sent = kept.command("session.send", message("still pending", { sentId: "same" }));
  await settle();
  const other = [
    create(SentMessageSchema, {
      sender: "other-device",
      sentId: "same",
      state: SentMessage_State.REMOVED,
    }),
  ];
  kept.settle("s1", other);
  expect(pendingUnsent(kept.unsent(), "s1", settledSentIds(other, kept.sender))).toHaveLength(1);
  const own = [
    create(SentMessageSchema, {
      sender: "device",
      sentId: "same",
      state: SentMessage_State.QUEUED,
    }),
  ];
  kept.settle("another-session", own);
  expect(kept.unsent()).toHaveLength(1);
  c.sent[0]!.answer({ accepted: true });
  await sent;
  expect(kept.unsent()).toHaveLength(1);
  // A first background snapshot includes 64 messages from another device
  // and the outcome of this device's sole retained copy.
  own[0]!.state = SentMessage_State.REMOVED;
  const snapshot = [
    ...Array.from({ length: 64 }, (_, i) =>
      create(SentMessageSchema, {
        sender: "other-device",
        sentId: String(i),
        state: SentMessage_State.REMOVED,
      }),
    ),
    ...own,
  ];
  kept.settle("s1", snapshot);
  expect(kept.unsent()).toEqual([]);
  kept.close();
});

it("sends a message even while device storage never answers", async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  vi.stubGlobal("indexedDB", { open: () => ({}) });
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  // Reading what was kept never ends either.
  void kept.start(() => {});
  void kept.command("session.send", message("hi", { sentId: "a" }));
  await vi.advanceTimersByTimeAsync(10_000);
  expect(c.sent.map((s) => s.name)).toEqual(["session.send"]);
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("sends again under its id a message the Node failed, then shows it failed, to send again", async () => {
  fakeTimers();
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  const out = kept.command("session.send", message("hi"));
  for (let i = 0; i < maxTries; i++) {
    await vi.advanceTimersByTimeAsync(10_000);
    expect(c.sent).toHaveLength(i + 1);
    c.sent[i]!.fail(
      i === 0 ? new Failure("internal", "storage failed") : new Uncertain(c.sent[i]!.id!, "lost"),
    );
  }
  // Told so, the composer restores nothing: the message stays, shown failed.
  expect(await out).toMatchObject({ accepted: false, code: failedCode });
  expect(c.sent.every((s) => String(s.id) === String(c.sent[0]!.id))).toBe(true);
  const [failed] = kept.unsent();
  expect(failed).toMatchObject({ text: "hi", code: "uncertain", unanswered: true });
  expect(pendingUnsent(kept.unsent(), "s1")).toEqual([]);
  // Sent again by the reader, it goes under its id, so it goes once.
  kept.send(failed!.id);
  await vi.advanceTimersByTimeAsync(0);
  expect(String(c.sent[maxTries]!.id)).toEqual(String(c.sent[0]!.id));
  c.sent[maxTries]!.answer({ accepted: true });
  await vi.advanceTimersByTimeAsync(0);
  expect(kept.unsent()).toEqual([]);
});

it("shows failed a message the linked Node does not answer in time, waiting for one out of reach", async () => {
  fakeTimers();
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  const out = kept.command("session.send", message("hi"));
  await vi.advanceTimersByTimeAsync(answerWaitMs * 2);
  expect(pendingUnsent(kept.unsent(), "s1")).toHaveLength(1);
  c.link();
  await vi.advanceTimersByTimeAsync(answerWaitMs);
  expect(await out).toMatchObject({ code: failedCode });
  expect(kept.unsent()).toMatchObject([{ text: "hi", code: "unanswered", unanswered: true }]);
  expect(pendingUnsent(kept.unsent(), "s1")).toEqual([]);
  expect(c.sent).toHaveLength(1);
});

it("counts the time linked across reconnects, so a link that keeps dropping still fails a message", async () => {
  fakeTimers();
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  c.link();
  const out = kept.command("session.send", message("hi"));
  let settled = false;
  void out.then(() => (settled = true));
  for (let linked = 0; linked < answerWaitMs; linked += answerWaitMs / 3) {
    await vi.advanceTimersByTimeAsync(answerWaitMs / 3 - 1);
    c.link();
  }
  await vi.advanceTimersByTimeAsync(10);
  expect(settled).toBe(true);
  expect(await out).toMatchObject({ code: failedCode });
  expect(c.sent).toHaveLength(1);
});

it("says a message is held up by a full connection, and that it failed so once out of time", async () => {
  fakeTimers();
  storage();
  const c = client();
  let told = (_: boolean) => {};
  const connection = {
    full: false,
    watch: (f: (full: boolean) => void) => {
      told = f;
      return () => {};
    },
  };
  const kept = new KeptCommands("n", "device", c, Date.now, undefined, connection);
  let changes = 0;
  await kept.start(() => changes++);
  c.link();
  const out = kept.command("session.send", message("hi"));
  await vi.advanceTimersByTimeAsync(0);
  expect(kept.unsent()[0]?.full).toBeUndefined();
  connection.full = true;
  const before = changes;
  told(true);
  expect(changes).toBe(before + 1);
  expect(kept.unsent()).toMatchObject([{ text: "hi", full: true }]);
  await vi.advanceTimersByTimeAsync(answerWaitMs);
  expect(await out).toMatchObject({ code: failedCode });
  const [failed] = kept.unsent();
  expect(failed).toMatchObject({ code: fullCode, unanswered: true });
  expect(failed?.full).toBeUndefined();
});

it("holds up no other conversation behind a message unanswered, each one's kept in order", async () => {
  storage();
  const c = client();
  const kept = new KeptCommands("n", "device", c);
  await kept.start(() => {});
  void kept.command("session.send", message("a1"));
  void kept.command("session.send", message("a2"));
  void kept.command("session.send", message("b1", { sessionId: "s2" }));
  await settle();
  expect(texts(c.sent)).toEqual(["a1", "b1"]);
  c.sent[1]!.answer({ accepted: true });
  await settle();
  expect(texts(c.sent)).toEqual(["a1", "b1"]);
  c.sent[0]!.answer({ accepted: true });
  await settle();
  expect(texts(c.sent)).toEqual(["a1", "b1", "a2"]);
});

it("gives up a file failing to upload while linked, holding up no other conversation", async () => {
  fakeTimers();
  storage();
  const c = client();
  let tries = 0;
  const kept = new KeptCommands("n", "device", c, Date.now, async () => {
    tries++;
    throw Object.assign(new Error("keeping other files"), { code: "busy" });
  });
  await kept.start(() => {});
  c.link();
  const out = kept.sendMessage("s1", "look", [{ name: "f", at: 0, data: new Blob(["f"]) }]);
  void kept.command("session.send", message("other", { sessionId: "s2" }));
  await vi.advanceTimersByTimeAsync(0);
  expect(texts(c.sent)).toEqual(["other"]);
  c.sent[0]!.answer({ accepted: true });
  await vi.advanceTimersByTimeAsync(10 * 60_000);
  expect(await out).toMatchObject({ code: failedCode });
  expect(tries).toBe(maxUploadTries);
  expect(kept.unsent()).toMatchObject([
    { text: "look", code: "busy", unanswered: true, waiting: [{ name: "f" }] },
  ]);
});
