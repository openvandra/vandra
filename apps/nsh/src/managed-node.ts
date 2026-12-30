import { cleanup, signal } from "nsh";
import { Application } from "nsh/desktop";
import { ManagedNode } from "vandra-keychain";
import type { NativeClient } from "./client/client.ts";
import {
  LOCAL_PROBE_POLL_MS,
  type LocalNode,
  LocalNodeMonitor,
  type LocalProbeResult,
  probeLocalNode,
} from "./client/local-node.ts";
import { networkNameError } from "./client/network-name.ts";

export interface ManagedNodeOptions {
  probe?: (signal: AbortSignal) => Promise<LocalProbeResult>;
  pollMs?: number;
  resumeLocal?: boolean;
}

export function managedNode(
  client?: NativeClient,
  manager: Pick<typeof ManagedNode, "exists" | "start" | "stop" | "status"> = ManagedNode,
  options: ManagedNodeOptions = {},
) {
  let current = client;
  let appKey = "";
  const busy = signal(true);
  const owned = signal(false);
  const exists = signal(false);
  const error = signal("");
  const localNode = signal<LocalNode | undefined>(undefined);
  const probingLocal = signal(false);
  const recovering = signal(false);
  const canDiscover = () => !closed && !owned() && (!exists() || recovering());
  let closed = false;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const makeMonitor = () =>
    new LocalNodeMonitor({
      pollMs: options.pollMs ?? LOCAL_PROBE_POLL_MS,
      probe: options.probe ?? ((probeSignal) => probeLocalNode({ signal: probeSignal })),
      shouldPoll: () => canDiscover() && !!current && current.snapshot.phase !== "paired",
      onChange: (found) => {
        if (!closed) localNode.set(found);
      },
    });
  let monitor = makeMonitor();

  const refreshLocal = async (): Promise<LocalProbeResult> => {
    if (!canDiscover()) return undefined;
    probingLocal.set(true);
    try {
      return await monitor.refresh();
    } finally {
      if (!closed) probingLocal.set(false);
    }
  };

  const waitForLocalProbe = async (): Promise<LocalProbeResult> => {
    if (!canDiscover()) return undefined;
    // A previous empty result says nothing about a Node launched since.
    // refresh joins an active probe or runs a new bounded loopback check.
    return monitor.refresh();
  };

  const quit = async () => {
    if (closed) return;
    closed = true;
    monitor.stop();
    if (timer !== undefined) clearTimeout(timer);
    try {
      await current?.close();
    } finally {
      try {
        await manager.stop();
      } finally {
        Application.quit();
      }
    }
  };
  let restartDelay = 1000;
  const poll = async () => {
    if (closed || !owned()) return;
    try {
      const status = await manager.status();
      if (closed || !owned()) return;
      if (status === "relaunch") return quit();
      if (status === "external" || status === "running") {
        restartDelay = 1000;
        error.set("");
        timer = setTimeout(() => void poll(), status === "external" ? 5000 : 1000);
        return;
      }
      if (options.resumeLocal || status === "external-stopped") {
        // The existing authenticated transport reconnects to the same Node.
        await manager.stop();
        if (closed) return;
        appKey = await manager.start("");
        if (closed) await manager.stop();
        else timer = setTimeout(() => void poll(), 1000);
        return;
      }
      error.set(
        status === "stopped"
          ? "Native Node stopped. Restart the app and choose Start saved Network."
          : status,
      );
    } catch (cause) {
      if (!closed && owned()) {
        error.set(String(cause));
        if (options.resumeLocal) {
          timer = setTimeout(() => void poll(), restartDelay);
          restartDelay = Math.min(30000, restartDelay * 2);
        }
      }
    }
  };
  const recoverDiscovery = async () => {
    if (closed) return;
    try {
      exists.set(await manager.exists());
    } catch (readError) {
      error.set(`${error()} ${readError}`);
    }
    // The helper can create its on-disk identity before the app connects.
    // Keep Start saved Network available alongside loopback discovery.
    if (closed) return;
    recovering.set(exists());
    monitor.start();
    void monitor.refresh();
  };
  const rollback = async (cause: unknown) => {
    appKey = "";
    if (timer !== undefined) clearTimeout(timer);
    if (owned()) monitor = makeMonitor();
    owned.set(false);
    error.set(String(cause));
    try {
      await manager.stop();
    } catch (stopError) {
      error.set(`${cause} Could not stop the Node. ${stopError}`);
    }
    await recoverDiscovery();
  };
  const start = async (name: string) => {
    error.set("");
    busy.set(true);
    const owner = current;
    owner?.cancelRestore();
    let stage: "checking" | "starting" | "started" = "checking";
    try {
      const saved = await manager.exists();
      if (closed || current !== owner) return;
      if (saved !== exists()) {
        exists.set(saved);
        if (!saved) monitor.start();
        throw new Error("The saved Network changed. Check it before starting again.");
      }
      if (owner) await owner.ensureClearForOwned(saved);
      if (closed || current !== owner) return;
      stage = "starting";
      const key = await manager.start(name);
      stage = "started";
      if (!closed && current === owner) await owner?.connectOwned(key, options.resumeLocal);
      if (closed || current !== owner) throw new Error("Network selection changed during startup.");
      // Publish ownership only after the client accepts the helper's identity.
      appKey = key;
      exists.set(true);
      owned.set(true);
      recovering.set(false);
      monitor.stop();
      localNode.set(undefined);
      void poll();
    } catch (cause) {
      if (stage === "started") await rollback(cause);
      else {
        error.set(String(cause));
        // A rejected start has already reaped the helper, but it may
        // have persisted the Node before it could return an app key.
        if (stage === "starting") await recoverDiscovery();
      }
    } finally {
      busy.set(false);
    }
  };
  const restore = async (client: NativeClient) => {
    if (options.resumeLocal && exists() && !owned()) {
      const saved = await client.store.load();
      if (closed || current !== client) return;
      if (saved) await client.restore();
      else await start("");
    } else await client.restore({ pendingOnly: exists() });
  };
  void (async () => {
    try {
      const hasOwn = await manager.exists();
      exists.set(hasOwn);
      if (!hasOwn) monitor.start();
      if (!closed && current) await restore(current);
    } catch (cause) {
      error.set(String(cause));
    } finally {
      busy.set(false);
    }
  })();
  Application.setQuitRequestOptions({ system: true });
  cleanup(Application.on("quitRequest", () => void quit()));
  cleanup(() => {
    closed = true;
    monitor.stop();
    if (timer !== undefined) clearTimeout(timer);
    void current?.close();
    void manager.stop();
  });
  return {
    attach: async (next?: NativeClient) => {
      const detached = !current;
      current = next;
      if (closed || busy() || !next) return;
      if (detached) void monitor.refresh();
      if (owned() && appKey) {
        busy.set(true);
        try {
          await next.connectOwned(appKey, options.resumeLocal);
        } catch (cause) {
          await rollback(cause);
        } finally {
          busy.set(false);
        }
      } else await restore(next);
    },
    reconnect: async () => {
      if (!closed && !busy()) await current?.restore();
    },
    refreshLocal,
    waitForLocalProbe,
    busy,
    owned,
    exists,
    error,
    localNode,
    probingLocal,
    recovering,
    start: async (name: string) => {
      if (closed || busy() || owned()) return;
      const validation = exists() ? undefined : networkNameError(name.trim());
      if (validation) {
        error.set(validation);
        return;
      }
      await start(name.trim());
    },
  };
}
export type ManagedNetwork = ReturnType<typeof managedNode>;
