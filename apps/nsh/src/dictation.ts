import { cleanup, effect, lifecycle, platform, signal } from "nsh";
import { Microphone } from "vandra-mobile";
import type { NativeClient } from "./client/client.ts";
import { type PcmCapture, startDictation } from "./client/dictation.ts";

export function dictation(client: NativeClient, capture: PcmCapture = Microphone) {
  // Android has no capture yet; without voice input the composer has no microphone.
  if (platform.os === "android" && capture === Microphone) return;
  const transcript = signal("");
  const interim = signal("");
  let take: Awaited<ReturnType<typeof startDictation>> | undefined;
  let current: AbortController | undefined;
  let starting = false;
  // The composer has no word for a start that was dropped without a fault: it
  // is told the take began with no time left, and ends it with no words.
  const dropped = signal(false);
  const cancel = () => {
    current?.abort();
    current = undefined;
    take = undefined;
  };
  cleanup(cancel);
  effect(() => {
    // A permission prompt over the app makes it inactive, not background: the
    // take that asked for the microphone survives being allowed it.
    if (lifecycle() !== "background") return;
    if (starting) dropped.set(true);
    cancel();
  });
  return {
    get transcript() {
      return transcript();
    },
    get interim() {
      return interim();
    },
    live: true,
    get maxDuration() {
      return dropped() ? 0 : 120;
    },
    /** Whether the composer should go on with the take; a cancelled one is no fault. */
    async onStart() {
      cancel();
      const own = new AbortController();
      current = own;
      dropped.set(false);
      starting = true;
      transcript.set("");
      interim.set("");
      try {
        const next = await startDictation(
          () => client.dictate(),
          capture,
          (text, unfinished) => {
            if (current === own) {
              transcript.set(text);
              interim.set(unfinished);
            }
          },
          own.signal,
        );
        if (own.signal.aborted) return dropped();
        take = next;
        return true;
      } catch (cause) {
        if (!own.signal.aborted) throw cause;
        return dropped();
      } finally {
        if (current === own || !current) starting = false;
      }
    },
    async onFinish() {
      if (dropped()) return "";
      if (!take) throw new Error("No dictation is active.");
      return take.finish();
    },
    onCancel: cancel,
  };
}
