import { Failure } from "@openvandra/keywire/state";
import type { Dictation, DictationChannel } from "@vandra/app";
import type { Recording } from "../shared/recorder.ts";

// Words are a take's words so far: text settled, interim still changing.
export type Words = { text: string; interim: string };

// DictationReason is why a take failed.
export type DictationReason =
  // No engine is set, or it cannot be reached.
  | "unavailable"
  // The take ran longer than the Node takes.
  | "tooLong"
  // The Node sent no last words in time.
  | "timeout"
  // The audio came faster than it could be sent.
  | "behind"
  | "failed";

export class DictationError extends Error {
  constructor(
    readonly reason: DictationReason,
    cause?: unknown,
  ) {
    super(`dictation: ${reason}`, { cause });
  }
}

// reasonOf says why a take failed from what its channel failed with.
export function reasonOf(error: unknown): DictationReason {
  if (error instanceof DictationError) return error.reason;
  if (error instanceof Failure) {
    if (error.code === "unavailable" || error.code === "not_found") return "unavailable";
    if (error.code === "invalid") return "tooLong";
  }
  return "failed";
}

// Take is one take under way.
export type Take = {
  // finish ends the audio and resolves with all the words made out,
  // interim ones included; again, with the same.
  finish: () => Promise<string>;
  // cancel drops the take.
  cancel: () => void;
};

export type TakeOptions = {
  open: () => Promise<DictationChannel>;
  record: (
    onChunk: (pcm: Uint8Array) => void,
    onLevel: (level: number) => void,
  ) => Promise<Recording>;
  onWords: (words: Words) => void;
  onLevel: (level: number) => void;
  // At most maxQueued chunks wait to be sent; more fail the take.
  maxQueued?: number;
  // finish waits this long for the last words.
  finishTimeoutMs?: number;
};

// startTake records and opens the take's channel at once, and starts as
// soon as the microphone records: audio recorded before the channel opens
// waits for it. It rejects with the recorder's error, a getUserMedia one,
// if the microphone would not start, and with a DictationError if the
// channel failed by then; one failing later fails the take.
export async function startTake({
  open,
  record,
  onWords,
  onLevel,
  maxQueued = 50,
  finishTimeoutMs = 15_000,
}: TakeOptions): Promise<Take> {
  const queue: Uint8Array[] = [];
  let channel: DictationChannel | undefined;
  let failure: DictationError | undefined;
  let ended = false;
  let sending: Promise<void> = Promise.resolve();
  let pumping = false;

  const fail = (error: unknown) => {
    failure ??= new DictationError(reasonOf(error), error);
    queue.length = 0;
    channel?.abandon();
  };
  const pump = () => {
    if (pumping || !channel || failure) return;
    pumping = true;
    const ch = channel;
    sending = (async () => {
      try {
        while (queue.length > 0 && !failure) await ch.send(queue.shift()!);
      } catch (e) {
        if (!ended) fail(e);
      } finally {
        pumping = false;
      }
    })();
  };
  const onChunk = (pcm: Uint8Array) => {
    if (failure || ended) return;
    if (queue.length >= maxQueued) return fail(new DictationError("behind"));
    queue.push(pcm);
    pump();
  };

  // The channel, or undefined once it failed (why in openFailure).
  let openFailure: unknown;
  let openFailed = false;
  const opening = open().then(
    (ch) => ch,
    (e: unknown) => {
      openFailed = true;
      openFailure = e;
      return undefined;
    },
  );
  let recording: Recording;
  try {
    recording = await record(onChunk, onLevel);
  } catch (e) {
    void opening.then((ch) => ch?.abandon());
    throw e;
  }
  if (openFailed) {
    recording.stop();
    throw new DictationError(reasonOf(openFailure), openFailure);
  }

  let words: Dictation | Words = { text: "", interim: "" };
  const heard = opening.then(async (ch) => {
    if (!ch) {
      fail(openFailure);
      recording.stop();
      return;
    }
    if (ended || failure) return ch.abandon();
    channel = ch;
    pump();
    try {
      for (;;) {
        const next = await ch.next();
        if (next === null) return;
        words = next;
        onWords({ text: next.text, interim: next.interim });
      }
    } catch (e) {
      if (!ended) fail(e);
    }
  });

  let finished: Promise<string> | undefined;
  const finish = async () => {
    recording.stop();
    // Opening and the last words, both in time.
    let timer: ReturnType<typeof setTimeout> | undefined;
    const late = new Promise<"late">((resolve) => {
      timer = setTimeout(() => resolve("late"), finishTimeoutMs);
    });
    try {
      const ch = await Promise.race([opening, late]);
      if (ch === "late") fail(new DictationError("timeout"));
      else if (!ch) fail(openFailure);
      if (failure || !ch || ch === "late") throw failure;
      pump();
      await sending;
      if (failure) throw failure;
      await ch.end().catch(fail);
      const outcome = await Promise.race([heard, late]);
      if (outcome === "late") fail(new DictationError("timeout"));
      if (failure) throw failure;
    } finally {
      clearTimeout(timer);
    }
    ended = true;
    // The engine's segments carry their own spaces, where a language has them.
    return (words.text + words.interim).trim();
  };
  return {
    finish: () => {
      finished ??= finish();
      return finished;
    },
    cancel() {
      ended = true;
      queue.length = 0;
      recording.stop();
      channel?.abandon();
    },
  };
}
