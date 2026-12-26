import type { Owner, PeerState, Reaching } from "@openvandra/keywire";
import type { Remote, RemoteState } from "@openvandra/keywire/state";
import { expect, it, vi } from "vitest";
import type { Device } from "./device.ts";
import { type Network, openNetwork } from "./network.ts";
import { Nodes, nodeEntries, nodeKey } from "./nodes.ts";

vi.mock("./network.ts", () => ({ openNetwork: vi.fn() }));
const bytes = (n: number) => new Uint8Array(32).fill(n);
const owner = (n: number): Owner => ({
  signingKey: bytes(n),
  noiseKey: bytes(n),
  nodeId: bytes(n).subarray(0, 16),
  name: `Node ${n}`,
  endpoints: [`ws://node-${n}.test`],
  relays: [],
  meta: new TextEncoder().encode("linux"),
  conflict: false,
});
function fixture() {
  let owners = [owner(1), owner(2)];
  let rosterChanged = () => {};
  let standingChanged = (_status: { standing: "ok" | "revoked" | "expired" }) => {};
  let connectionChanged = (_peers: PeerState[], _reaching: Reaching[]) => {};
  let peers: PeerState[] = [];
  const remoteWatchers = new Map<string, (state: RemoteState) => void>();
  const remotes = new Map<string, Remote>();
  const network = {
    close: vi.fn().mockResolvedValue(undefined),
    client: {
      peers: () => peers,
      watch: (f: typeof connectionChanged) => {
        connectionChanged = f;
        return vi.fn();
      },
    },
    remote: (key: Uint8Array) => {
      const remote = {
        state: "waiting",
        close: vi.fn(),
        watch: (f: (state: RemoteState) => void) => {
          remoteWatchers.set(nodeKey(key), f);
          f("waiting");
          return vi.fn();
        },
      } as unknown as Remote;
      remotes.set(nodeKey(key), remote);
      return remote;
    },
  } as unknown as Network;
  vi.mocked(openNetwork).mockResolvedValue(network);
  const device = {
    node: bytes(1),
    url: "ws://entry.test",
    roster: { owners: () => owners, networkName: () => "Network" },
    watchRoster: (f: () => void) => {
      rosterChanged = f;
      return vi.fn();
    },
    watch: (f: typeof standingChanged) => {
      standingChanged = f;
      f({ standing: "ok" });
      return vi.fn();
    },
  } as unknown as Device;
  return {
    device,
    network,
    standing: (standing: "ok" | "revoked" | "expired") => standingChanged({ standing }),
    remotes,
    remoteWatchers,
    roster: (next: Owner[]) => {
      owners = next;
      rosterChanged();
    },
    connections: (next: PeerState[], reaching: Reaching[] = []) => {
      peers = next;
      connectionChanged(next, reaching);
    },
    // rtts changes the round trips without telling watchers, as keywire does.
    rtts: (next: PeerState[]) => {
      peers = next;
    },
  };
}
it("caps admitted owners while preserving the entry URL and decoding OS metadata", () => {
  const { device } = fixture();
  const entries = nodeEntries(
    Array.from({ length: 40 }, (_, n) => owner(n)),
    device,
  );
  expect(entries).toHaveLength(32);
  expect(entries[0]).toMatchObject({
    key: nodeKey(bytes(1)),
    os: "linux",
    endpoints: ["ws://entry.test", "ws://node-1.test"],
  });
  expect(nodeEntries([{ ...owner(1), conflict: true }], device)).toEqual([]);
});
it("retains remotes across renames, closes removed owners, and mirrors connection information", async () => {
  const f = fixture();
  const nodes = new Nodes(f.device, vi.fn());
  await nodes.ready;
  const remote = f.remotes.get(nodeKey(bytes(2)))!;
  f.roster([owner(1), { ...owner(2), name: "Renamed" }]);
  expect(nodes.snapshot()[1]!.client).toBe(remote);
  f.connections([
    { key: bytes(2), path: "forwarded", since: 1, rtt: 42, via: { carrier: bytes(1) } },
  ]);
  f.remoteWatchers.get(nodeKey(bytes(2)))!("connected");
  expect(nodes.snapshot()[1]!.entry).toMatchObject({
    state: "connected",
    path: "forwarded",
    via: "Node 1",
  });
  expect(nodes.latency.rtt(nodeKey(bytes(2)))).toBe(42);
  f.connections([], [{ key: bytes(2), dialing: false, failures: 3 }]);
  f.remoteWatchers.get(nodeKey(bytes(2)))!("waiting");
  expect(nodes.snapshot()[1]!.entry).toMatchObject({ retries: 3, path: undefined, via: undefined });
  expect(nodes.latency.rtt(nodeKey(bytes(2)))).toBe(0);
  f.roster([owner(1)]);
  expect(remote.close).toHaveBeenCalledOnce();
  nodes.close();
  expect(f.network.close).toHaveBeenCalledOnce();
});
it("closes a network that finishes opening after the runtime closes", async () => {
  const f = fixture();
  const opening = Promise.withResolvers<Network>();
  vi.mocked(openNetwork).mockReturnValue(opening.promise);
  const nodes = new Nodes(f.device, vi.fn());
  nodes.close();
  opening.resolve(f.network);
  await nodes.ready;
  expect(f.network.close).toHaveBeenCalledOnce();
  expect(nodes.snapshot()).toEqual([]);
});

it("stops the network when the device loses standing", async () => {
  const f = fixture();
  const onStanding = vi.fn();
  const nodes = new Nodes(f.device, onStanding);
  await nodes.ready;
  f.standing("revoked");
  expect(onStanding).toHaveBeenCalledWith("revoked");
  expect(f.network.close).toHaveBeenCalledOnce();
  expect(nodes.snapshot()).toEqual([]);
  f.roster([owner(1)]);
  expect(nodes.snapshot()).toEqual([]);
});

it("shows a round trip that changed while nothing else did", async () => {
  vi.useFakeTimers();
  try {
    const f = fixture();
    const nodes = new Nodes(f.device, vi.fn());
    await nodes.ready;
    const peer = (rtt: number): PeerState => ({ key: bytes(2), path: "direct", since: 1, rtt });
    f.connections([peer(40)]);
    expect(nodes.latency.rtt(nodeKey(bytes(2)))).toBe(40);
    f.rtts([peer(9)]);
    vi.advanceTimersByTime(1000);
    expect(nodes.latency.rtt(nodeKey(bytes(2)))).toBe(9);
    nodes.close();
  } finally {
    vi.useRealTimers();
  }
});

it("keeps the last connection across renames and reloads without dating an unseen machine", async () => {
  let saved = "{}";
  vi.stubGlobal("localStorage", {
    getItem: () => saved,
    setItem: (_key: string, value: string) => {
      saved = value;
    },
  });
  const f = fixture();
  const nodes = new Nodes(f.device, vi.fn());
  await nodes.ready;
  try {
    const watch = f.remoteWatchers.get(nodeKey(bytes(2)))!;
    watch("connected");
    watch("waiting");
    const at = nodes.snapshot()[1]!.entry.lastSeen;
    expect(at).toBeGreaterThan(0);
    f.roster([owner(1), { ...owner(2), name: "Kitchen" }]);
    expect(nodes.snapshot()[1]!.entry.lastSeen).toBe(at);
    nodes.close();
    const next = new Nodes(f.device, vi.fn());
    await next.ready;
    expect(next.snapshot()[1]!.entry.lastSeen).toBe(at);
    expect(next.snapshot()[0]!.entry.lastSeen).toBeUndefined();
    const moreRecent = Date.now();
    saved = JSON.stringify({ [nodeKey(bytes(2))]: moreRecent });
    f.remoteWatchers.get(nodeKey(bytes(1)))!("connected");
    expect(JSON.parse(saved)[nodeKey(bytes(2))]).toBe(moreRecent);
    f.roster([owner(1)]);
    expect(JSON.parse(saved)[nodeKey(bytes(2))]).toBeUndefined();
    next.close();
  } finally {
    nodes.close();
    vi.unstubAllGlobals();
  }
});
