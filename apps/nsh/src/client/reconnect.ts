import type { Client, Conn, PeerState } from "@openvandra/keywire";
import { dial, dialVia, dialViaRelay } from "@openvandra/keywire/dial";
import type { Remote } from "@openvandra/keywire/state";
import { hex } from "./outbox.ts";
import { within } from "./timeout.ts";

// ready() reuses the current path. Keep the Node ends of our dials so we can
// retire a silent path without closing the shared relay or forwarding Node.
export class NodeDialers {
  #paths = new Map<Conn, string>();

  track = (path: Conn, route = "direct") => {
    this.#paths.set(path, route);
    void path.closed.then(() => this.#paths.delete(path));
    return path;
  };

  direct: typeof dial = (...args) => dial(...args).then(this.track);
  forwarded: typeof dialVia = (via, options) =>
    dialVia(via, options).then((path) => this.track(path, hex(via.peer)));
  relayed: typeof dialViaRelay = (...args) =>
    dialViaRelay(...args).then((path) => this.track(path, "relayed"));
  rtc = async (): Promise<never> => {
    throw new Error("RTC is unavailable in the native preview");
  };

  // syncRoster takes the current route. Leave its idle alternatives alone.
  to(key: string, peer?: PeerState) {
    const via = peer?.via;
    const route = via && "carrier" in via ? hex(via.carrier) : (peer?.path ?? "direct");
    for (const [path, kind] of this.#paths) {
      if (kind === route && !path.goingAway && hex(path.peer) === key) return path;
    }
  }
}

// keywire keeps roster paths. An explicit pairing URL is outside that roster.
export function reconnectEndpoint(
  client: Pick<Client, "connect"> & Partial<Pick<Client, "peers">>,
  remote: Pick<Remote, "watch" | "state">,
  url: string,
  key: Uint8Array<ArrayBuffer>,
) {
  let stopped = false;
  let delay = 500;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let attempt: AbortController | undefined;
  // A draining path can still carry subscriptions after it stopped accepting
  // new streams. Keep trying the saved URL until there is a current path.
  const connected = () =>
    remote.state === "connected" &&
    (!client.peers || client.peers().some((peer) => hex(peer.key) === hex(key)));
  const schedule = (wait = delay) => {
    if (stopped || connected() || timer || attempt) return;
    timer = setTimeout(() => {
      timer = undefined;
      if (stopped || connected()) return;
      attempt = new AbortController();
      void within((signal) => client.connect(url, key, signal), {
        ms: 10_000,
        signal: attempt.signal,
      })
        .catch(() => {})
        .finally(() => {
          attempt = undefined;
          delay = connected() ? 500 : Math.min(delay * 2, 30000);
          schedule();
        });
    }, wait);
  };
  const unwatch = remote.watch((state) => {
    if (state === "connected") {
      clearTimeout(timer);
      timer = undefined;
      delay = 500;
    } else schedule();
  });
  const stop = () => {
    stopped = true;
    unwatch();
    clearTimeout(timer);
    attempt?.abort();
  };
  return Object.assign(stop, {
    retry() {
      clearTimeout(timer);
      timer = undefined;
      schedule(0);
    },
  });
}
