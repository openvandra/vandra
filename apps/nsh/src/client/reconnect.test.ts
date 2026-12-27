import type { RemoteState } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { reconnectEndpoint } from "./reconnect.ts";

test("closing cancels the sole in-flight retry and stops watching", async () => {
  let notify: (state: RemoteState) => void = () => {};
  let unwatched = false;
  let signal: AbortSignal | undefined;
  const remote = {
    state: "waiting" as RemoteState,
    watch: (fn: typeof notify) => {
      notify = fn;
      fn("waiting");
      return () => {
        unwatched = true;
      };
    },
  };
  const stop = reconnectEndpoint(
    {
      connect: async (_url, _key, cancellation) => {
        signal = cancellation;
        await new Promise<void>((resolve) =>
          cancellation?.addEventListener("abort", () => resolve(), { once: true }),
        );
      },
    },
    remote,
    "ws://127.0.0.1:7878/ws",
    new Uint8Array(32),
  );
  notify("waiting");
  notify("waiting");
  await new Promise((resolve) => setTimeout(resolve, 550));
  expect(signal?.aborted).toBe(false);
  stop();
  expect(signal?.aborted).toBe(true);
  expect(unwatched).toBe(true);
});
