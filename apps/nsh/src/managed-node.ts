import type { DeviceStore, StoredDevice } from "@openvandra/keywire/nodekit";
import { cleanup, signal } from "nsh";
import { Application } from "nsh/desktop";
import { ManagedNode } from "vandra-keychain";
import { parseAppKey } from "./client/app-key.ts";
import type { NativeClient } from "./client/client.ts";
import {
  LOCAL_PROBE_POLL_MS,
  type LocalNode,
  LocalNodeMonitor,
  type LocalProbeResult,
  probeLocalNode,
} from "./client/local-node.ts";
import { networkNameError } from "./client/network-name.ts";
import { hex } from "./client/outbox.ts";
import { STORE_TIMEOUT_MS, within } from "./client/timeout.ts";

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
  let restorePairing = false;
  let localOverride = false;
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

  let updateTimer: ReturnType<typeof setTimeout> | undefined;
  let upgrading = false;
  let pendingAttachment = false;
  let generation = 0;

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
    if (updateTimer !== undefined) clearTimeout(updateTimer);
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
    const version = generation;
    const active = () => !closed && !upgrading && owned() && version === generation;
    if (!active()) return;
    try {
      const status = await manager.status();
      if (!active()) return;
      if (status === "external" || status === "running") {
        restartDelay = 1000;
        error.set("");
        timer = setTimeout(() => void poll(), status === "external" ? 5000 : 1000);
        return;
      }
      if (options.resumeLocal || status === "external-stopped") {
        // The existing authenticated transport reconnects to the same Node.
        await manager.stop();
        if (!active()) return;
        const key = await manager.start("");
        if (!active()) {
          if (!owned() || closed) await manager.stop();
          return;
        }
        appKey = key;
        timer = setTimeout(() => void poll(), 1000);
        return;
      }
      error.set(
        status === "stopped"
          ? "Native Node stopped. Restart the app and choose Start saved Network."
          : status,
      );
    } catch (cause) {
      if (active()) {
        error.set(String(cause));
        if (options.resumeLocal) {
          timer = setTimeout(() => void poll(), restartDelay);
          restartDelay = Math.min(30000, restartDelay * 2);
        }
      }
    }
  };
  // Client-only desktops and onboarding also follow a signed bundle swap.
  const checkUpgrade = async () => {
    if (closed) return;
    try {
      // Let startup (including delayed store retries) finish before draining.
      if (!busy() && (await ManagedNode.upgradeReady()) && !closed && !busy()) {
        // Invalidate status reads that may finish after a cancelled relaunch.
        generation++;
        upgrading = true;
        if (timer !== undefined) clearTimeout(timer);
        await ManagedNode.drainForUpgrade();
        if (closed) return;
        if (await ManagedNode.relaunchAfterDrain()) return quit();
      }
    } catch (cause) {
      if (!closed) error.set(String(cause));
    }
    if (closed) return;
    if (upgrading) {
      upgrading = false;
      void poll();
      resumeAttachment();
    }
    updateTimer = setTimeout(() => void checkUpgrade(), 3000);
  };
  updateTimer = setTimeout(() => void checkUpgrade(), 3000);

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
    generation++;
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
  const start = async (name: string, previous?: StoredDevice, explicit = false) => {
    error.set("");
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
      const device = previous ? parseAppKey(key, true).device : undefined;
      if (previous && device && owner && !closed && current === owner) {
        if (
          hex(previous.network) !== hex(device.network) ||
          hex(previous.node) !== hex(device.node)
        ) {
          if (!explicit) {
            await manager.stop();
            if (!closed && current === owner) await owner.restore();
            return;
          }
          previous = undefined;
        }
      }
      if (previous && device && owner && !closed && current === owner) {
        // A manually paired device can belong to this Node without being its app device.
        if (previous.url !== device.url) {
          const saved = await within(() => owner.store.load(), { ms: STORE_TIMEOUT_MS });
          if (
            closed ||
            current !== owner ||
            !saved?.records.length ||
            saved.device.url !== previous.url ||
            hex(saved.device.network) !== hex(previous.network) ||
            hex(saved.device.node) !== hex(previous.node) ||
            hex(saved.device.sealed.publicKey) !== hex(previous.sealed.publicKey)
          )
            throw new Error("The saved pairing changed during startup. Try again.");
          await owner.store.save({ ...saved.device, url: device.url }, saved.records);
        }
        if (!closed && current === owner) await owner.restore();
      } else if (!closed && current === owner)
        await owner?.connectOwned(key, options.resumeLocal, explicit);
      if (closed || current !== owner) throw new Error("Network selection changed during startup.");
      // Publish ownership only after the client accepts the helper's identity.
      restorePairing = !!previous;
      localOverride = explicit && !previous;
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
        if (stage === "starting") {
          if (previous && !closed && current === owner) await owner?.restore();
          else await recoverDiscovery();
        }
      }
    }
  };
  const restore = async (
    client: NativeClient,
    explicitStart = false,
    retries = 0,
  ): Promise<void> => {
    if (options.resumeLocal && exists() && !owned()) {
      let saved: Awaited<ReturnType<DeviceStore["load"]>>;
      try {
        saved = await within(() => client.store.load(), {
          ms: STORE_TIMEOUT_MS,
          message: "Reading the saved pairing timed out. Try again.",
        });
      } catch (cause) {
        if (closed || current !== client) return;
        if (explicitStart) throw cause;
        if (!retries) {
          error.set(String(cause));
          await client.restore();
          return;
        }
        await new Promise((resolve) => setTimeout(resolve, 500));
        if (!closed && current === client && !upgrading) await restore(client, false, retries - 1);
        return;
      }
      if (closed || current !== client) return;
      if (!saved) await start("");
      else if (saved.records.length && saved.device.url.startsWith("ws://127.0.0.1:"))
        await start("", saved.device, explicitStart);
      else if (explicitStart) await start("", undefined, true);
      else await client.restore();
    } else await client.restore({ pendingOnly: exists() });
  };
  // A Network switch may replace the client while startup or an upgrade owns the Node.
  function resumeAttachment() {
    if (closed || busy() || upgrading || !pendingAttachment || !current) return;
    void attach(current);
  }
  function finishStartup() {
    busy.set(false);
    resumeAttachment();
  }
  async function attach(next?: NativeClient) {
    const detached = !current;
    current = next;
    pendingAttachment = !!next;
    if (closed || busy() || upgrading || !next) return;
    pendingAttachment = false;
    if (detached) void monitor.refresh();
    busy.set(true);
    try {
      if (owned() && appKey) {
        if (restorePairing) await next.restore();
        else await next.connectOwned(appKey, options.resumeLocal, localOverride);
      } else await restore(next);
    } catch (cause) {
      if (closed || current !== next) return;
      if (owned()) await rollback(cause);
      else {
        error.set(String(cause));
        await next.restore();
      }
    } finally {
      finishStartup();
    }
  }
  void (async () => {
    try {
      const hasOwn = await manager.exists();
      exists.set(hasOwn);
      if (!hasOwn) monitor.start();
      pendingAttachment = false;
      if (!closed && current) await restore(current, false, 2);
    } catch (cause) {
      error.set(String(cause));
    } finally {
      finishStartup();
    }
  })();
  Application.setQuitRequestOptions({ system: true });
  cleanup(Application.on("quitRequest", () => void quit()));
  cleanup(() => {
    closed = true;
    if (updateTimer !== undefined) clearTimeout(updateTimer);
    monitor.stop();
    if (timer !== undefined) clearTimeout(timer);
    void current?.close();
    void manager.stop();
  });
  return {
    attach,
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
      if (closed || upgrading || busy() || owned()) return;
      const validation = exists() ? undefined : networkNameError(name.trim());
      if (validation) {
        error.set(validation);
        return;
      }
      busy.set(true);
      try {
        if (options.resumeLocal && exists() && current) await restore(current, true);
        else await start(name.trim());
      } catch (cause) {
        error.set(String(cause));
      } finally {
        finishStartup();
      }
    },
  };
}
export type ManagedNetwork = ReturnType<typeof managedNode>;
