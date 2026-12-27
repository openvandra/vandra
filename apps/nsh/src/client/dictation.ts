import type { DictationChannel } from "@vandra/app";
import { withinControl } from "./timeout.ts";

export interface PcmCapture {
  start(): Promise<number>;
  next(id: number): Promise<string | null>;
  stop(id: number): Promise<void>;
  finish(id: number): Promise<void>;
}
const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

const dictationWithin = <T>(
  work: (left: () => boolean) => Promise<T>,
  ms: number,
  signal: AbortSignal | undefined,
  release: (late: T) => unknown,
) =>
  withinControl((left) => work(left), {
    ms,
    signal,
    timeoutMessage: "The microphone did not start.",
    cancelMessage: "Dictation was cancelled.",
    release,
  });

// A capture still starting for a take already cancelled, by its device: a
// permission prompt cannot be taken back, so the next take waits for it.
const starting = new WeakMap<PcmCapture, Promise<void>>();

/** One capture and one send in flight; no unbounded audio queue. */
export async function startDictation(
  open: () => Promise<DictationChannel>,
  capture: PcmCapture,
  words: (text: string, interim: string) => void,
  // Drops the take, whether it is starting or records: no frame is sent after.
  signal?: AbortSignal,
  // A start that never settles must hand the composer back to typing. The
  // capture's own limit is 30 seconds, for a permission prompt being read:
  // this one is longer, and only for a capture that never answers.
  limits = { open: 15000, capture: 35000 },
) {
  const channel = await dictationWithin(open, limits.open, signal, (late) => late.abandon()).result;
  let id: number;
  try {
    const before = starting.get(capture);
    const start = dictationWithin(
      async (left) => {
        await before;
        if (left()) throw new Error("Dictation was cancelled.");
        return capture.start();
      },
      limits.capture,
      signal,
      (late) => capture.stop(late),
    );
    starting.set(capture, start.settled);
    id = await start.result;
  } catch (error) {
    channel.abandon();
    throw error;
  }
  // Cancelled as the capture answered, before anything could hear of it.
  if (signal?.aborted) {
    channel.abandon();
    await capture.stop(id);
    throw new Error("Dictation was cancelled.");
  }
  let running = true;
  let cancelled = false;
  let error: unknown;
  let text = "";
  const stop = () => {
    running = false;
    void capture.stop(id);
  };
  const fail = (cause: unknown) => {
    error ??= cause;
    stop();
    channel.abandon();
  };
  const timeout = setTimeout(() => fail(new Error("Dictation is limited to two minutes.")), 120000);
  const heard = (async () => {
    try {
      for (;;) {
        const next = await channel.next();
        if (!next) break;
        if (next.text.length + next.interim.length > 65536)
          throw new Error("Dictation text exceeds the limit.");
        text = next.text + next.interim;
        words(next.text, next.interim);
      }
    } catch (cause) {
      if (!cancelled) fail(cause);
    }
  })();
  const sent = (async () => {
    try {
      while (running) {
        const encoded = await capture.next(id);
        if (cancelled) break;
        if (encoded === null) {
          await wait(20);
          continue;
        }
        if (encoded.length > 10924) throw new Error("Audio frame exceeds the limit.");
        const pcm = Uint8Array.from(atob(encoded), (c) => c.charCodeAt(0));
        if (!pcm.length || pcm.length > 8192 || pcm.length % 2)
          throw new Error("Invalid audio frame.");
        await channel.send(pcm);
      }
    } catch (cause) {
      if (!cancelled) fail(cause);
    }
  })();
  let finishing: Promise<string> | undefined;
  const cancel = () => {
    cancelled = true;
    signal?.removeEventListener("abort", cancel);
    clearTimeout(timeout);
    stop();
    channel.abandon();
  };
  signal?.addEventListener("abort", cancel, { once: true });
  return {
    cancel,
    finish() {
      finishing ??= (async () => {
        running = false;
        let timer: ReturnType<typeof setTimeout> | undefined;
        try {
          const complete = (async () => {
            await sent;
            if (error) throw error;
            await capture.finish(id);
            for (let i = 0; i < 32; i++) {
              const frame = await capture.next(id);
              if (frame === null) break;
              if (frame.length > 10924) throw new Error("Audio frame exceeds the limit.");
              const bytes = Uint8Array.from(atob(frame), (c) => c.charCodeAt(0));
              if (!bytes.length || bytes.length > 8192 || bytes.length % 2)
                throw new Error("Invalid audio frame.");
              await channel.send(bytes);
            }
            await capture.stop(id);
            await channel.end();
            await heard;
            if (error) throw error;
            return text.trim();
          })();
          return await Promise.race([
            complete,
            new Promise<never>((_, reject) => {
              timer = setTimeout(() => reject(new Error("Dictation timed out.")), 15000);
            }),
          ]);
        } finally {
          clearTimeout(timer);
          cancel();
        }
      })();
      return finishing;
    },
  };
}
