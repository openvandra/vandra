import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { Failure, type Mirror, State } from "@openvandra/keywire/state";
import {
  CONNECTIONS,
  HISTORY,
  PAIRINGS,
  PastSessionSchema,
  PROJECTS,
  REQUESTS,
  SCRATCH,
  ScratchSchema,
  SESSIONS,
  WorktreesSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { createBlackholeRemote } from "./blackhole-remote.ts";
import { NativeClient } from "./client.ts";
import { Decoding } from "./decoding.ts";
import { NodeStore } from "./node-store.ts";
import { ProjectClient } from "./projects.ts";
import { toldOn } from "./told-mirror.ts";
import { WorktreeClient } from "./worktrees.ts";

const denied = () => new Failure("permission_denied", "Lost access");
const poll = () => new Promise<void>((resolve) => setTimeout(resolve, 180));

function fixture() {
  const source = createBlackholeRemote({
    collections: {
      ...Object.fromEntries(
        [SESSIONS, PROJECTS, REQUESTS, CONNECTIONS, PAIRINGS].map((name) => [
          name,
          [{ id: "private", data: new Uint8Array() }],
        ]),
      ),
      [SCRATCH]: [
        { id: SCRATCH, data: toBinary(ScratchSchema, create(ScratchSchema, { path: "/tmp" })) },
      ],
      [HISTORY]: [
        {
          id: "past",
          data: toBinary(PastSessionSchema, create(PastSessionSchema, { id: "past" })),
        },
      ],
    },
  });
  const mirrors = new Map<string, Mirror>();
  const open = source.remote.mirror.bind(source.remote);
  source.remote.mirror = (name, changed) => {
    const mirror = open(name, changed);
    mirrors.set(name, mirror);
    return mirror;
  };
  const revoke = (name: string) => Object.assign(mirrors.get(name)!, { error: denied() });
  return { ...source, revoke };
}

for (const reconnect of [false, true])
  test(`a background Node drops denied base collections ${reconnect ? "before reconnect" : "after sync"}`, async () => {
    const { remote, revoke } = fixture();
    const node = new NodeStore({
      name: "Test",
      key: "test",
      noiseKey: new Uint8Array(32),
      resourceId: "res",
      os: "linux",
      relays: [],
      remote,
      decoding: new Decoding(),
      ownKey: "own",
    });
    try {
      const base = [node.sessions, node.projects, node.requests, node.connections, node.pairings];
      await Promise.all(base.map((store) => store.settled()));
      expect(base.map((store) => store.size)).toEqual([1, 1, 1, 1, 1]);
      for (const name of [SESSIONS, PROJECTS, REQUESTS, CONNECTIONS, PAIRINGS]) revoke(name);
      if (reconnect) node.close(true);
      else await poll();
      expect(base.map((store) => store.size)).toEqual([0, 0, 0, 0, 0]);
    } finally {
      node.close();
    }
  });

for (const resume of [false, true])
  test(`denied sessions do not return in the sidebar after ${resume ? "resume" : "switch"}`, async () => {
    const state = State.open;
    const kept = KeptDevice.open;
    const net = new SyntheticNetwork([
      { sessions: 1, projects: 1, running: 0 },
      { sessions: 2, projects: 1, running: 0 },
    ]);
    net.install(State, KeptDevice);
    const client = new NativeClient(memoryDeviceStore());
    try {
      await client.restore();
      const other = net.nodes[1]!;
      const sidebar = () => client.snapshot.sidebarNodes.find((node) => node.key === other.key);
      for (let i = 0; i < 40 && sidebar()?.sessions.length !== 2; i++) await toldOn();
      expect(sidebar()?.sessions).toHaveLength(2);
      if (!resume) await client.selectNode(other.key);
      const mirror = [...other.mirrors].find((m) => m.collection === SESSIONS)!;
      Object.assign(mirror, { error: denied(), synced: false });
      if (resume) await client.resume();
      else {
        await poll();
        expect(client.snapshot.sessions).toEqual([]);
        await client.selectNode(net.nodes[0]!.key);
      }
      expect(sidebar()?.sessions).toEqual([]);
      expect(sidebar()?.projects).toHaveLength(1);
    } finally {
      await client.close();
      Object.assign(State, { open: state });
      Object.assign(KeptDevice, { open: kept });
    }
  });

test("decoded rows report a silent denial after sync and drop cached rows", async () => {
  const { remote, revoke, say } = fixture();
  const published: number[] = [];
  const rows = new Decoding().follow(
    remote,
    HISTORY,
    (bytes) => bytes,
    (r) => published.push(r.list.length),
  );
  try {
    await rows.settled();
    expect(published).toEqual([1]);
    revoke(HISTORY);
    await poll();
    expect(published).toEqual([1, 0]);
    expect(rows.synced).toBe(false);
    expect(rows.entries.size).toBe(0);
    say(HISTORY, [{ id: "late", data: new Uint8Array() }]);
    await toldOn();
    expect(published).toEqual([1, 0]);
  } finally {
    rows.close();
  }
});

test("project scratch and history are dropped separately after silent access loss", async () => {
  const { remote, revoke } = fixture();
  const client = new ProjectClient();
  client.attach(remote, "test");
  client.select(true);
  try {
    await toldOn();
    expect(client.snapshot.scratch).toBe("/tmp");
    expect(client.snapshot.history).toHaveLength(1);
    revoke(SCRATCH);
    await poll();
    expect(client.snapshot.scratch).toBe("");
    expect(client.snapshot.history).toHaveLength(1);
    revoke(HISTORY);
    await poll();
    expect(client.snapshot.history).toEqual([]);
  } finally {
    client.select(false);
  }
});

test("a same-node reconnect cannot carry denied project mirrors across the switch", async () => {
  const { remote, revoke } = fixture();
  const client = new ProjectClient();
  client.attach(remote, "test");
  client.select(true, "/repo");
  await toldOn();
  expect(client.snapshot.history).toHaveLength(1);
  expect(client.snapshot.scratch).toBe("/tmp");
  revoke(HISTORY);
  revoke(SCRATCH);
  client.attach(undefined, "test");
  expect(client.snapshot.history).toEqual([]);
  expect(client.snapshot.scratch).toBe("");
});

for (const page of ["project", "composer"] as const)
  test(`${page} keeps checkouts on a network failure but clears them on permission denial`, async () => {
    const { remote, calls } = fixture();
    const project = new ProjectClient();
    const worktrees = new WorktreeClient();
    const client = page === "project" ? project : worktrees;
    const checkouts = () =>
      page === "project"
        ? (project.snapshot.worktrees?.checkouts ?? [])
        : worktrees.snapshot.checkouts;
    try {
      client.attach(remote, "test");
      if (page === "project") project.select(true, "/repo");
      else void worktrees.select("/repo");
      calls[0]!.resolve(
        toBinary(WorktreesSchema, create(WorktreesSchema, { checkouts: [{ path: "/private" }] })),
      );
      await toldOn();
      expect(checkouts()).toHaveLength(1);
      for (const cause of [new Error("offline"), denied()]) {
        const refresh = client.refresh().catch(() => {});
        calls.at(-1)!.reject(cause);
        await refresh;
        expect(checkouts()).toHaveLength(cause instanceof Failure ? 0 : 1);
      }
      expect(client.snapshot.error).toContain("Lost access");
      expect(worktrees.snapshot.branches).toEqual([]);
      expect(worktrees.snapshot.read).toBe(false);
    } finally {
      project.select(false);
      worktrees.clear();
    }
  });
