import type { Client } from "@openvandra/keywire";
import type { Remote } from "@openvandra/keywire/state";

// keywire keeps roster paths. An explicit pairing URL is outside that roster.
export function reconnectEndpoint(
  client: Pick<Client, "connect">,
  remote: Pick<Remote, "watch" | "state">,
  url: string,
  key: Uint8Array<ArrayBuffer>,
) {
  let stopped = false;
  let delay = 500;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let attempt: AbortController | undefined;
  const schedule = () => {
    if (stopped || remote.state === "connected" || timer || attempt) return;
    timer = setTimeout(() => {
      timer = undefined;
      attempt = new AbortController();
      const timeout = setTimeout(() => attempt?.abort(), 10000);
      void client
        .connect(url, key, attempt.signal)
        .catch(() => {})
        .finally(() => {
          clearTimeout(timeout);
          attempt = undefined;
          delay = remote.state === "connected" ? 500 : Math.min(delay * 2, 30000);
          schedule();
        });
    }, delay);
  };
  const unwatch = remote.watch((state) => {
    if (state === "connected") {
      clearTimeout(timer);
      timer = undefined;
      delay = 500;
    } else schedule();
  });
  return () => {
    stopped = true;
    unwatch();
    clearTimeout(timer);
    attempt?.abort();
  };
}
