import { Failure } from "@openvandra/keywire/state";
import type { Dictation, DictationChannel } from "@vandra/app";
import { expect, test } from "vitest";
import { DictationError, reasonOf, startTake, type Words } from "./dictation.ts";

// fakeChannel is a Node's end of a take, driven by the test.
function fakeChannel() {
  const sent: Uint8Array[] = [];
  const waiting: ((d: Dictation | null | Error) => void)[] = [];
  const ready: (Dictation | null | Error)[] = [];
  let ended = false;
  let abandoned = false;
  const push = (d: Dictation | null | Error) => {
    const w = waiting.shift();
    if (w) w(d);
    else ready.push(d);
  };
  const channel: DictationChannel = {
    send: async (pcm) => {
      sent.push(pcm);
    },
    next: () =>
      new Promise((resolve, reject) => {
        const take = (d: Dictation | null | Error) => (d instanceof Error ? reject(d) : resolve(d));
        const r = ready.shift();
        if (r !== undefined) take(r);
        else waiting.push(take);
      }),
    end: async () => {
      ended = true;
    },
    abandon: () => {
      abandoned = true;
      push(new Error("abandoned"));
    },
  };
  return {
    channel,
    sent,
    words: (text: string, interim = "") => push({ text, interim } as Dictation),
    done: () => push(null),
    failWith: (e: Error) => push(e),
    get ended() {
      return ended;
    },
    get abandoned() {
      return abandoned;
    },
  };
}

// fakeRecorder records whatever the test says it heard.
function fakeRecorder() {
  let chunk: ((pcm: Uint8Array) => void) | undefined;
  let stopped = false;
  return {
    record: async (onChunk: (pcm: Uint8Array) => void) => {
      chunk = onChunk;
      return {
        stop: () => {
          if (!stopped) chunk?.(new Uint8Array([9, 9]));
          stopped = true;
        },
      };
    },
    hear: (bytes: number[]) => chunk?.(new Uint8Array(bytes)),
    get stopped() {
      return stopped;
    },
  };
}

const tick = () => new Promise((r) => setTimeout(r, 0));

test("a take streams its audio, shows words as they come, and finishes with the last", async () => {
  const node = fakeChannel();
  const mic = fakeRecorder();
  const seen: Words[] = [];
  const take = await startTake({
    open: async () => node.channel,
    record: mic.record,
    onWords: (w) => seen.push(w),
    onLevel: () => {},
  });
  mic.hear([1, 2]);
  node.words("Rename", "the");
  await tick();
  expect(seen).toEqual([{ text: "Rename", interim: "the" }]);
  const finished = take.finish();
  await tick();
  // The rest of the audio went before the end of the take.
  expect(node.sent.map((c) => [...c])).toEqual([
    [1, 2],
    [9, 9],
  ]);
  expect(node.ended).toBe(true);
  node.words("Rename the helper", "");
  node.done();
  expect(await finished).toBe("Rename the helper");
  expect(mic.stopped).toBe(true);
});

test("words still changing when the Node ends are kept, joined as the engine gives them", async () => {
  for (const [text, interim, said] of [
    [" Rename ", "the helper ", "Rename the helper"],
    ["重命名", "这个函数", "重命名这个函数"],
  ] as const) {
    const node = fakeChannel();
    const take = await startTake({
      open: async () => node.channel,
      record: fakeRecorder().record,
      onWords: () => {},
      onLevel: () => {},
    });
    node.words(text, interim);
    node.done();
    expect(await take.finish()).toBe(said);
  }
});

test("a channel the Node will not open stops the microphone and says why", async () => {
  const mic = fakeRecorder();
  const started = startTake({
    open: async () => {
      throw new Failure("unavailable", "no engine");
    },
    record: mic.record,
    onWords: () => {},
    onLevel: () => {},
  });
  await expect(started).rejects.toMatchObject({ reason: "unavailable" });
  expect(mic.stopped).toBe(true);
});

test("a take starts once the microphone records, its audio waiting for the channel", async () => {
  const node = fakeChannel();
  const opening = Promise.withResolvers<DictationChannel>();
  const mic = fakeRecorder();
  const take = await startTake({
    open: () => opening.promise,
    record: mic.record,
    onWords: () => {},
    onLevel: () => {},
  });
  mic.hear([1, 2]);
  opening.resolve(node.channel);
  await tick();
  expect(node.sent.map((c) => [...c])).toEqual([[1, 2]]);

  // A channel failing after the start fails the take and lets go of the microphone.
  const failing = Promise.withResolvers<DictationChannel>();
  const other = fakeRecorder();
  const failed = await startTake({
    open: () => failing.promise,
    record: other.record,
    onWords: () => {},
    onLevel: () => {},
  });
  failing.reject(new Failure("unavailable", "no engine"));
  await tick();
  expect(other.stopped).toBe(true);
  await expect(failed.finish()).rejects.toMatchObject({ reason: "unavailable" });
  take.cancel();
});

test("a microphone that will not start rejects with its own error", async () => {
  const node = fakeChannel();
  const denied = new DOMException("", "NotAllowedError");
  const started = startTake({
    open: async () => node.channel,
    record: async () => {
      throw denied;
    },
    onWords: () => {},
    onLevel: () => {},
  });
  await expect(started).rejects.toBe(denied);
  expect(node.abandoned).toBe(true);
});

test("a take failing midway fails its finish, and cancel abandons the channel", async () => {
  const node = fakeChannel();
  const take = await startTake({
    open: async () => node.channel,
    record: fakeRecorder().record,
    onWords: () => {},
    onLevel: () => {},
  });
  node.failWith(new Failure("invalid", "too long"));
  await tick();
  await expect(take.finish()).rejects.toMatchObject({ reason: "tooLong" });

  const other = fakeChannel();
  const mic = fakeRecorder();
  const cancelled = await startTake({
    open: async () => other.channel,
    record: mic.record,
    onWords: () => {},
    onLevel: () => {},
  });
  cancelled.cancel();
  expect(other.abandoned).toBe(true);
  expect(mic.stopped).toBe(true);
  // What was held when cancelled is not sent.
  expect(other.sent).toEqual([]);
});

test("audio is bounded while the channel opens, and the Node's last words in time", async () => {
  const node = fakeChannel();
  const opening = Promise.withResolvers<DictationChannel>();
  const mic = fakeRecorder();
  const started = startTake({
    open: () => opening.promise,
    record: mic.record,
    onWords: () => {},
    onLevel: () => {},
    maxQueued: 2,
  });
  await tick();
  for (let i = 0; i < 3; i++) mic.hear([i, i]);
  opening.resolve(node.channel);
  const take = await started;
  await expect(take.finish()).rejects.toMatchObject({ reason: "behind" });

  const slow = fakeChannel();
  const late = await startTake({
    open: async () => slow.channel,
    record: fakeRecorder().record,
    onWords: () => {},
    onLevel: () => {},
    finishTimeoutMs: 10,
  });
  await expect(late.finish()).rejects.toMatchObject({ reason: "timeout" });
  expect(slow.abandoned).toBe(true);
});

test("reasons of failures", () => {
  expect(reasonOf(new Failure("unavailable", ""))).toBe("unavailable");
  expect(reasonOf(new Failure("invalid", ""))).toBe("tooLong");
  expect(reasonOf(new DictationError("timeout"))).toBe("timeout");
  expect(reasonOf(new Error("lost"))).toBe("failed");
});
