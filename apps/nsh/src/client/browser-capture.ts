import { create } from "@bufbuild/protobuf";
import { type BrowserInput, BrowserInputSchema } from "@vandra/app";
import { decodeFrame } from "./base64.ts";

import { withinControl } from "./timeout.ts";
export interface BrowserCapture {
  start(): Promise<number>;
  next(id: number): Promise<string | null>;
  stop(id: number): Promise<void>;
}
/** Latest-frame native queues and one awaited send bound memory during backpressure. */
export async function captureBrowserMedia(
  capture: BrowserCapture,
  video: boolean,
  send: (input: BrowserInput) => Promise<void>,
  failed: (error: unknown) => void,
  signal?: AbortSignal,
  startTimeoutMs = 35_000,
) {
  const id = await withinControl(() => capture.start(), {
    ms: startTimeoutMs,
    signal,
    timeoutMessage: "The capture device did not start.",
    cancelMessage: "Media capture was cancelled.",
    release: (late) => capture.stop(late),
  }).result;
  let active = true;
  const stop = () => {
    if (!active) return;
    active = false;
    clearTimeout(timer);
    void capture.stop(id);
  };
  const timer = setTimeout(stop, 120000);
  void (async () => {
    try {
      while (active) {
        const encoded = await capture.next(id);
        if (!active) break;
        if (encoded === null) {
          await new Promise((resolve) => setTimeout(resolve, 30));
          continue;
        }
        if (encoded.length > (video ? 262144 : 10924))
          throw new Error("Media frame exceeds the limit.");
        const data = await decodeFrame(encoded, () => active);
        if (!active || !data) break;
        if (!data.length || (!video && data.length % 2)) throw new Error("Invalid media frame.");
        await send(
          create(BrowserInputSchema, {
            kind: { case: "mediaChunk", value: { video, data, sampleRate: video ? 0 : 16000 } },
          }),
        );
      }
    } catch (error) {
      if (active) failed(error);
    } finally {
      stop();
    }
  })();
  return stop;
}
