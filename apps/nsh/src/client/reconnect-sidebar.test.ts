import { KeptDevice, memoryDeviceStore, type StoredDevice } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { SESSIONS, USAGE_HOURS } from "@vandra/app";
import { expect, test } from "nsh/test";
import { sendBlocked } from "../send-blocked.ts";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { NativeClient } from "./client.ts";
import { toldOn } from "./told-mirror.ts";

const emptySavedDevice = {} as StoredDevice;

test("reconnecting keeps other machines' sidebar rows listed until replaced, while forgetting clears them", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([
    { sessions: 3, projects: 1, running: 0 },
    { sessions: 3, projects: 1, running: 0 },
  ]);
  network.install(State, KeptDevice);
  const memory = memoryDeviceStore();
  let holdLoad: Promise<void> | undefined;
  let onLoad: (() => void) | undefined;
  const store = {
    ...memory,
    load: async () => {
      onLoad?.();
      if (holdLoad) await holdLoad;
      return memory.load();
    },
  };
  const client = new NativeClient(store);
  let releaseLoad = () => {};
  try {
    await client.restore();
    for (let i = 0; i < 100; i++) {
      if (client.snapshot.connected && client.snapshot.sidebarNodes[0]?.sessions.length === 3)
        break;
      await toldOn();
    }
    expect(client.snapshot.sidebarNodes[0]?.sessions).toHaveLength(3);
    expect(client.snapshot.sessionsReady).toBe(true);

    // Pause resume() right after #release() enters store.load(): no timing dependency.
    holdLoad = new Promise<void>((resolve) => {
      releaseLoad = resolve;
    });
    const loadEntered = new Promise<void>((resolve) => {
      onLoad = resolve;
    });
    const resuming = client.resume();
    await loadEntered;
    onLoad = undefined;
    expect(client.snapshot.sidebarNodes).toHaveLength(1);
    expect(client.snapshot.sidebarNodes[0]?.sessions).toHaveLength(3);
    expect(client.snapshot.sessionsReady).toBe(false);

    releaseLoad();
    holdLoad = undefined;
    await resuming;

    await client.forget();
    expect(client.snapshot.sidebarNodes).toEqual([]);
    expect(client.snapshot.sessionsReady).toBe(false);
  } finally {
    releaseLoad();
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});

test("losing the saved pairing during resume clears sidebarNodes, sessions, projects and topology", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([
    { sessions: 2, projects: 1, running: 0 },
    { sessions: 2, projects: 1, running: 0 },
  ]);
  network.install(State, KeptDevice);
  const memory = memoryDeviceStore();
  let lostMode: "none" | "empty-records" | "missing" = "none";
  const store = {
    ...memory,
    load: async () => {
      const saved = await memory.load();
      if (lostMode === "empty-records")
        return { device: saved?.device ?? emptySavedDevice, records: [] };
      if (lostMode === "missing") return undefined;
      return saved;
    },
  };
  const client = new NativeClient(store);
  try {
    await client.restore();
    for (let i = 0; i < 100; i++) {
      if (
        client.snapshot.connected &&
        client.snapshot.sessionsReady &&
        client.snapshot.sidebarNodes[0]?.sessions.length === 2
      )
        break;
      await toldOn();
    }
    expect(client.snapshot.sidebarNodes).toHaveLength(1);
    expect(client.snapshot.sessions).toHaveLength(2);
    expect(client.snapshot.projects).toHaveLength(1);

    // Case 1: admission records vanished (saved && !saved.records.length).
    lostMode = "empty-records";
    await client.resume();
    expect(client.snapshot.phase).toBe("unpaired");
    expect(client.snapshot.sidebarNodes).toEqual([]);
    expect(client.snapshot.sessions).toEqual([]);
    expect(client.snapshot.projects).toEqual([]);
    expect(client.snapshot.topology).toEqual([]);
    expect(client.snapshot.sessionsReady).toBe(false);
    expect(client.snapshot.error).toContain("admission has not been recovered");

    // Re-restore, then lose the device record completely (!device).
    lostMode = "none";
    await client.restore();
    for (let i = 0; i < 100; i++) {
      if (
        client.snapshot.connected &&
        client.snapshot.sessionsReady &&
        client.snapshot.sidebarNodes[0]?.sessions.length === 2
      )
        break;
      await toldOn();
    }
    expect(client.snapshot.sidebarNodes).toHaveLength(1);

    lostMode = "missing";
    KeptDevice.open = async () => undefined;
    await client.resume();
    expect(client.snapshot.phase).toBe("unpaired");
    expect(client.snapshot.sidebarNodes).toEqual([]);
    expect(client.snapshot.sessions).toEqual([]);
    expect(client.snapshot.projects).toEqual([]);
    expect(client.snapshot.topology).toEqual([]);
    expect(client.snapshot.sessionsReady).toBe(false);
    expect(client.snapshot.error).toContain("Saved pairing is unavailable");
  } finally {
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});

test("corrupt rows keep hours and sessionsReady usable, clear own decode error on recovery, and ignore background overwrites", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([
    { sessions: 2, projects: 1, running: 0 },
    { sessions: 2, projects: 1, running: 0 },
  ]);
  network.install(State, KeptDevice);
  const client = new NativeClient();
  try {
    await client.restore();
    client.watchUsage(true);
    for (let i = 0; i < 100; i++) {
      if (
        client.snapshot.connected &&
        client.snapshot.sessionsReady &&
        client.snapshot.hours?.length === 2 &&
        client.snapshot.sidebarNodes[0]?.sessions.length === 2
      )
        break;
      await toldOn();
    }
    expect(client.snapshot.sessions).toHaveLength(2);
    expect(client.snapshot.hours).toHaveLength(2);
    expect(client.snapshot.error).toBe("");

    // 1. Corrupt row in USAGE_HOURS: remaining hours stay visible (not undefined) and error clears on removal.
    const primary = network.nodes[0]!;
    primary.put(USAGE_HOURS, "corrupt-hour", new Uint8Array([0xff, 0xff, 0xff, 0xff, 0xff]));
    for (let i = 0; i < 100; i++) {
      if (client.snapshot.error) break;
      await toldOn();
    }
    expect(client.snapshot.error).not.toBe("");
    expect(client.snapshot.hours).toHaveLength(2);
    primary.remove(USAGE_HOURS, "corrupt-hour");
    for (let i = 0; i < 100; i++) {
      if (!client.snapshot.error) break;
      await toldOn();
    }
    expect(client.snapshot.error).toBe("");
    expect(client.snapshot.hours).toHaveLength(2);

    // 2. Corrupt row in SESSIONS: sessionsReady stays true so drafts are not blocked.
    primary.put(SESSIONS, "corrupt-session", new Uint8Array([0xff, 0xff, 0xff, 0xff, 0xff]));
    for (let i = 0; i < 100; i++) {
      if (client.snapshot.error) break;
      await toldOn();
    }
    const primaryDecodeError = client.snapshot.error;
    expect(primaryDecodeError).not.toBe("");
    expect(client.snapshot.sessionsReady).toBe(true);
    expect(client.snapshot.sessions).toHaveLength(2);
    expect(
      sendBlocked({
        connected: client.snapshot.connected,
        disabled: false,
        work: "",
        creation: undefined,
        ownBlocked: false,
        waiting: client.snapshot.sessionsReady ? "" : "Looking",
      }),
    ).toBe("");
    // Sending a draft is not blocked by the corrupt sibling row: outbox accepts it cleanly.
    await client.sendTo(client.snapshot.sessions[0]!.id, "Synthetic draft");
    expect(client.snapshot.unsent.some((entry) => entry.text === "Synthetic draft")).toBe(true);

    // 3. Background machine decode error must NOT overwrite the existing Snapshot.error.
    const peer = network.nodes[1]!;
    peer.put(SESSIONS, "peer-corrupt", new Uint8Array([0xff, 0xff, 0xff, 0xff, 0xff]));
    await toldOn();
    expect(client.snapshot.error).toBe(primaryDecodeError);
    peer.remove(SESSIONS, "peer-corrupt");
    await toldOn();
    expect(client.snapshot.error).toBe(primaryDecodeError);

    // 4. Removing the primary corrupt row clears its own decode error.
    primary.remove(SESSIONS, "corrupt-session");
    for (let i = 0; i < 100; i++) {
      if (!client.snapshot.error) break;
      await toldOn();
    }
    expect(client.snapshot.error).toBe("");

    // 5. If another error replaced Snapshot.error, recovering a decode error does not clear it.
    primary.put(SESSIONS, "corrupt-again", new Uint8Array([0xff, 0xff, 0xff, 0xff, 0xff]));
    for (let i = 0; i < 100; i++) {
      if (client.snapshot.error) break;
      await toldOn();
    }
    expect(client.snapshot.error).not.toBe("");
    // Simulate another unrelated error via a failing store.load() in resume() — or directly
    // verify via Decoding that onRecovered does not clear a different Snapshot.error:
    const otherError = "Synthetic unrelated error";
    client.snapshot = { ...client.snapshot, error: otherError };
    primary.remove(SESSIONS, "corrupt-again");
    await toldOn();
    expect(client.snapshot.error).toBe(otherError);
  } finally {
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});

test("resume guards #clearPairing against concurrent failing forget() and close()", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([
    { sessions: 2, projects: 1, running: 0 },
    { sessions: 2, projects: 1, running: 0 },
  ]);
  network.install(State, KeptDevice);
  const memory = memoryDeviceStore();
  let holdLoad: Promise<void> | undefined;
  let onLoad: (() => void) | undefined;
  let returnEmptyOnce = false;
  let failClear = false;
  const store = {
    ...memory,
    load: async () => {
      onLoad?.();
      if (holdLoad) await holdLoad;
      const saved = await memory.load();
      if (returnEmptyOnce) {
        returnEmptyOnce = false;
        return { device: saved?.device ?? emptySavedDevice, records: [] };
      }
      return saved;
    },
    clear: async () => {
      if (failClear) throw new Error("Synthetic keychain clear failure");
      return memory.clear();
    },
  };
  const client = new NativeClient(store);
  let releaseLoad = () => {};
  try {
    await client.restore();
    for (let i = 0; i < 100; i++) {
      if (client.snapshot.connected && client.snapshot.sessionsReady) break;
      await toldOn();
    }

    // Case 1: resume() paused in store.load() (about to return empty records),
    // while forget() runs and fails in store.clear() -> old resume must not
    // clearPairing, so forget()'s catch rollback resume() reconnects.
    holdLoad = new Promise<void>((resolve) => {
      releaseLoad = resolve;
    });
    const loadEntered = new Promise<void>((resolve) => {
      onLoad = resolve;
    });
    returnEmptyOnce = true;
    const resuming = client.resume();
    await loadEntered;
    onLoad = undefined;
    failClear = true;
    const forgetting = client.forget().catch((cause) => String(cause));
    releaseLoad();
    holdLoad = undefined;
    await resuming;
    expect(await forgetting).toContain("Synthetic keychain clear failure");
    // Rollback resume() reconnects because phase remained "paired".
    for (let i = 0; i < 100; i++) {
      if (client.snapshot.phase === "paired" && client.snapshot.connected) break;
      await toldOn();
    }
    expect(client.snapshot.phase).toBe("paired");
    expect(client.snapshot.connected).toBe(true);

    // Case 2: resume() paused in store.load() while close() runs ->
    // old resume must not mutate snapshot after close().
    holdLoad = new Promise<void>((resolve) => {
      releaseLoad = resolve;
    });
    const loadEntered2 = new Promise<void>((resolve) => {
      onLoad = resolve;
    });
    returnEmptyOnce = true;
    const resuming2 = client.resume();
    await loadEntered2;
    onLoad = undefined;
    const phaseBeforeClose = client.snapshot.phase;
    const sidebarBeforeClose = client.snapshot.sidebarNodes.length;
    const closing = client.close();
    releaseLoad();
    holdLoad = undefined;
    await Promise.all([resuming2, closing]);
    expect(client.snapshot.phase).toBe(phaseBeforeClose);
    expect(client.snapshot.sidebarNodes).toHaveLength(sidebarBeforeClose);
  } finally {
    releaseLoad();
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});

test("switching machines keeps unrelated peers' sidebar rows visible and never duplicates a node", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([
    { sessions: 2, projects: 1, running: 0 },
    { sessions: 2, projects: 1, running: 0 },
    { sessions: 3, projects: 1, running: 0 },
  ]);
  network.install(State, KeptDevice);
  const client = new NativeClient();
  const thirdKey = network.nodes[2]!.key;
  const duplicated: string[] = [];
  const thirdCounts: number[] = [];
  let trackingSwitch = false;
  const stop = client.watch((state) => {
    if (state.nodeId && state.sidebarNodes.some((node) => node.key === state.nodeId))
      duplicated.push(state.nodeId);
    if (trackingSwitch) {
      const third = state.sidebarNodes.find((node) => node.key === thirdKey);
      thirdCounts.push(third?.sessions.length ?? 0);
    }
  });
  try {
    await client.restore();
    for (let i = 0; i < 100; i++) {
      if (
        client.snapshot.connected &&
        client.snapshot.sidebarNodes.find((node) => node.key === thirdKey)?.sessions.length === 3
      )
        break;
      await toldOn();
    }
    expect(
      client.snapshot.sidebarNodes.find((node) => node.key === thirdKey)?.sessions,
    ).toHaveLength(3);

    trackingSwitch = true;
    await client.selectNode(network.nodes[1]!.key);
    for (let i = 0; i < 100; i++) {
      if (client.snapshot.connected && client.snapshot.sessionsReady) break;
      await toldOn();
    }
    expect(client.snapshot.nodeId).toBe(network.nodes[1]!.key);
    expect(duplicated).toEqual([]);
    // Unrelated peer (machine 2) must keep its 3 sidebar sessions in every snapshot during the switch.
    expect(thirdCounts.length).toBeGreaterThan(0);
    expect(thirdCounts.every((count) => count === 3)).toBe(true);
  } finally {
    stop();
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});

test("reconnecting and switching with 40-row batches keeps a large peer's retained list until synced and removes deleted rows", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([
    { sessions: 2, projects: 1, running: 0 },
    { sessions: 2, projects: 1, running: 0 },
    { sessions: 2000, projects: 4, running: 0 },
  ]);
  network.install(State, KeptDevice);
  const memory = memoryDeviceStore();
  let holdLoad: Promise<void> | undefined;
  let onLoad: (() => void) | undefined;
  const store = {
    ...memory,
    load: async () => {
      onLoad?.();
      if (holdLoad) await holdLoad;
      return memory.load();
    },
  };
  const client = new NativeClient(store);
  const thirdKey = network.nodes[2]!.key;
  const peerSessions = () =>
    client.snapshot.sidebarNodes.find((node) => node.key === thirdKey)?.sessions ?? [];
  const waitPeerCount = async (expected: number) => {
    for (let i = 0; i < 200; i++) {
      if (client.snapshot.connected && peerSessions().length === expected) return;
      await toldOn();
    }
  };
  const counts: number[] = [];
  let tracking = false;
  const stop = client.watch((state) => {
    if (!tracking) return;
    const third = state.sidebarNodes.find((node) => node.key === thirdKey);
    counts.push(third?.sessions.length ?? 0);
  });
  let releaseLoad = () => {};
  try {
    await client.restore();
    await waitPeerCount(2000);
    const initialSessions = peerSessions();
    expect(initialSessions).toHaveLength(2000);

    // 1. Reconnect with 40-row batches while 20 sessions were deleted offline.
    network.batchRows = 40;
    const deletedOnResume = initialSessions.slice(0, 20).map((session) => session.id);
    holdLoad = new Promise<void>((resolve) => {
      releaseLoad = resolve;
    });
    const loadEntered = new Promise<void>((resolve) => {
      onLoad = resolve;
    });
    tracking = true;
    const resuming = client.resume();
    await loadEntered;
    onLoad = undefined;
    for (const id of deletedOnResume) network.nodes[2]!.remove(SESSIONS, id);
    releaseLoad();
    holdLoad = undefined;
    await resuming;
    await waitPeerCount(1980);
    const afterResume = peerSessions();
    expect(afterResume).toHaveLength(1980);
    for (const id of deletedOnResume)
      expect(afterResume.some((session) => session.id === id)).toBe(false);
    expect(counts.every((count) => count === 2000 || count === 1980)).toBe(true);
    const firstReplaced = counts.indexOf(1980);
    expect(firstReplaced).toBeGreaterThan(-1);
    expect(counts.slice(firstReplaced).every((count) => count === 1980)).toBe(true);

    // 2. Switch machines with 40-row batches while 20 more sessions are deleted on the peer.
    // With resident NetworkStore mirrors, peer mirrors remain live across switches.
    counts.length = 0;
    const deletedOnSwitch = afterResume.slice(0, 20).map((session) => session.id);
    for (const id of deletedOnSwitch) network.nodes[2]!.remove(SESSIONS, id);
    await client.selectNode(network.nodes[1]!.key);
    await waitPeerCount(1960);
    const afterSwitch = peerSessions();
    expect(afterSwitch).toHaveLength(1960);
    for (const id of deletedOnSwitch)
      expect(afterSwitch.some((session) => session.id === id)).toBe(false);
    expect(counts.every((count) => count === 1980 || count === 1960)).toBe(true);
    const switchReplaced = counts.indexOf(1960);
    expect(switchReplaced).toBeGreaterThan(-1);
    expect(counts.slice(switchReplaced).every((count) => count === 1960)).toBe(true);
  } finally {
    releaseLoad();
    stop();
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});

test("initial fallback roster keeps pending account switches on other machines until the real roster arrives", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([
    { sessions: 1, projects: 1, running: 0 },
    { sessions: 1, projects: 1, running: 0 },
  ]);
  network.install(State, KeptDevice);
  const installedOpen = KeptDevice.open;
  let ownersReady = false;
  let emitRoster: (() => void) | undefined;
  let networkId = "";
  let switchScope = "";
  let finishSwitch: ((error?: string) => void) | undefined;
  const client = new NativeClient();
  const secondKey = network.nodes[1]!.key;
  const toHex = (bytes: Uint8Array) =>
    Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  Object.assign(KeptDevice, {
    open: async (...args: Parameters<typeof KeptDevice.open>) => {
      const device = await installedOpen(...args);
      if (!device) return undefined;
      networkId = toHex(device.network);
      switchScope = `${networkId}/${secondKey}/session-1`;
      finishSwitch = client.accountSwitches.begin(switchScope, "Work");
      const baseOwners = device.roster.owners.bind(device.roster);
      const baseWatch = device.watchRoster.bind(device);
      Object.assign(device.roster, {
        owners: () => (ownersReady ? baseOwners() : []),
      });
      Object.assign(device, {
        watchRoster: (fn: () => void) => {
          emitRoster = fn;
          const stop = baseWatch(fn);
          return () => {
            if (emitRoster === fn) emitRoster = undefined;
            stop();
          };
        },
      });
      return device;
    },
  });
  try {
    await client.restore();
    expect(client.snapshot.networkId).toBe(networkId);
    expect(client.snapshot.nodeId).toBe(network.nodes[0]!.key);
    expect(client.accountSwitches.target(switchScope)).toBe("Work");

    ownersReady = true;
    emitRoster?.();
    expect(client.accountSwitches.target(switchScope)).toBe("Work");

    const goneScope = `${networkId}/missing-node/session-2`;
    client.accountSwitches.begin(goneScope, "Personal");
    emitRoster?.();
    expect(client.accountSwitches.target(goneScope)).toBeUndefined();
    expect(client.accountSwitches.target(switchScope)).toBe("Work");
    finishSwitch?.();
  } finally {
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});
