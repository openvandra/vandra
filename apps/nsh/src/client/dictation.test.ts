import type { Dictation, DictationChannel } from "@vandra/app";
import { expect, test } from "nsh/test";
import { type PcmCapture, startDictation } from "./dictation.ts";

function fixture(frame = "AAA=") {
  let closed = false;
  let released!: () => void;
  const end = new Promise<void>((resolve) => {
    released = resolve;
  });
  let delivered = false;
  let stops = 0;
  let frames = [frame];
  const sent: Uint8Array[] = [];
  const channel: DictationChannel = {
    send: async (bytes) => {
      sent.push(bytes);
    },
    end: async () => {
      released();
    },
    abandon: () => {
      closed = true;
      released();
    },
    next: async () => {
      await end;
      if (closed || delivered) return null;
      delivered = true;
      return {
        $typeName: "vandra.app.v1.Dictation",
        text: "Synthetic words",
        interim: "",
      } as Dictation;
    },
  };
  const capture: PcmCapture = {
    start: async () => 1,
    next: async () => frames.shift() ?? null,
    stop: async () => {
      stops++;
      frames = [];
    },
    finish: async () => {
      frames.push("AQACAA==");
    },
  };
  return { channel, capture, sent, stopped: () => stops, closed: () => closed };
}
test("dictation drains final PCM and waits for the Node's final transcript", async () => {
  const f = fixture();
  const take = await startDictation(
    async () => f.channel,
    f.capture,
    () => {},
  );
  expect(await take.finish()).toBe("Synthetic words");
  expect(f.sent.flatMap((bytes) => [...bytes])).toEqual([0, 0, 1, 0, 2, 0]);
  expect(f.stopped() > 0).toBe(true);
});
test("invalid audio and capture denial abandon the channel without inferred text", async () => {
  for (const frame of ["AA==", "A".repeat(10928)]) {
    const f = fixture(frame);
    const take = await startDictation(
      async () => f.channel,
      f.capture,
      () => {},
    );
    await expect(take.finish()).rejects.toThrow();
    expect(f.closed()).toBe(true);
    expect(f.sent.length).toBe(0);
  }
  const denied = fixture();
  denied.capture.start = async () => {
    throw new Error("Denied");
  };
  await expect(
    startDictation(
      async () => denied.channel,
      denied.capture,
      () => {},
    ),
  ).rejects.toThrow("Denied");
  expect(denied.closed()).toBe(true);
});
test("a start that never settles fails and releases what arrives late", async () => {
  const f = fixture();
  let begin!: (id: number) => void;
  f.capture.start = () =>
    new Promise<number>((resolve) => {
      begin = resolve;
    });
  await expect(
    startDictation(
      async () => f.channel,
      f.capture,
      () => {},
      undefined,
      { open: 50, capture: 50 },
    ),
  ).rejects.toThrow("The microphone did not start.");
  expect(f.closed()).toBe(true);
  begin(1);
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(f.stopped() > 0).toBe(true);
});
test("a permission answered after the open limit still starts", async () => {
  const f = fixture();
  f.capture.start = () => new Promise<number>((resolve) => setTimeout(() => resolve(1), 60));
  const take = await startDictation(
    async () => f.channel,
    f.capture,
    () => {},
    undefined,
    { open: 20, capture: 500 },
  );
  expect(await take.finish()).toBe("Synthetic words");
});
test("an open that throws while disconnected leaves no timer and starts no capture", async () => {
  const f = fixture();
  let started = false;
  f.capture.start = async () => {
    started = true;
    return 1;
  };
  const set = globalThis.setTimeout;
  const clear = globalThis.clearTimeout;
  const armed = new Set<unknown>();
  globalThis.setTimeout = ((run: () => void, ms?: number) => {
    const id = set(run, ms);
    armed.add(id);
    return id;
  }) as typeof setTimeout;
  globalThis.clearTimeout = ((id: Parameters<typeof clearTimeout>[0]) => {
    armed.delete(id);
    clear(id);
  }) as typeof clearTimeout;
  try {
    await expect(
      startDictation(
        () => {
          throw new Error("Not connected");
        },
        f.capture,
        () => {},
        undefined,
        { open: 20, capture: 20 },
      ),
    ).rejects.toThrow("Not connected");
  } finally {
    globalThis.setTimeout = set;
    globalThis.clearTimeout = clear;
  }
  // A timer left armed would reject here with nobody listening.
  expect(armed.size).toBe(0);
  await new Promise((resolve) => setTimeout(resolve, 50));
  expect(started).toBe(false);
});
test("cancelling discards the take and releases capture", async () => {
  const f = fixture();
  const take = await startDictation(
    async () => f.channel,
    f.capture,
    () => {},
  );
  take.cancel();
  expect(f.closed()).toBe(true);
  expect(f.stopped() > 0).toBe(true);
});
// Lets every promise already due settle.
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));
const deferred = <T>() => {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
};

test("cancelling while the channel opens ends at once and never reaches the microphone", async () => {
  const f = fixture();
  const opening = deferred<DictationChannel>();
  let starts = 0;
  f.capture.start = async () => ++starts;
  const abort = new AbortController();
  const start = startDictation(
    () => opening.promise,
    f.capture,
    () => {},
    abort.signal,
  );
  await settle();
  abort.abort();
  await expect(start).rejects.toThrow("cancelled");
  expect(f.closed()).toBe(false);
  opening.resolve(f.channel);
  await settle();
  expect(f.closed()).toBe(true);
  expect(starts).toBe(0);
  expect(f.sent.length).toBe(0);
});
test("cancelling while the capture starts ends at once and stops it when it comes", async () => {
  const f = fixture();
  const begun = deferred<number>();
  f.capture.start = () => begun.promise;
  const abort = new AbortController();
  const start = startDictation(
    async () => f.channel,
    f.capture,
    () => {},
    abort.signal,
  );
  await settle();
  abort.abort();
  await expect(start).rejects.toThrow("cancelled");
  expect(f.closed()).toBe(true);
  expect(f.stopped()).toBe(0);
  begun.resolve(1);
  await settle();
  expect(f.stopped()).toBe(1);
  expect(f.sent.length).toBe(0);
});
test("a take started over a cancelled one waits for its capture to be released", async () => {
  const f = fixture();
  const prompt = deferred<number>();
  const order: string[] = [];
  let starts = 0;
  f.capture.start = async () => {
    order.push(`start ${++starts}`);
    return starts === 1 ? prompt.promise : starts;
  };
  f.capture.stop = async (id) => {
    order.push(`stop ${id}`);
  };
  const first = new AbortController();
  const cancelled = startDictation(
    async () => f.channel,
    f.capture,
    () => {},
    first.signal,
  );
  await settle();
  first.abort();
  await expect(cancelled).rejects.toThrow("cancelled");
  const next = fixture();
  const start = startDictation(
    async () => next.channel,
    f.capture,
    () => {},
  );
  await settle();
  expect(order).toEqual(["start 1"]);
  prompt.resolve(1);
  const take = await start;
  expect(order).toEqual(["start 1", "stop 1", "start 2"]);
  expect(f.sent.length).toBe(0);
  take.cancel();
});
