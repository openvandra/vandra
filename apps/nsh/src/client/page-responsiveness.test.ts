import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { Failure, type Remote, State } from "@openvandra/keywire/state";
import {
  ADMISSION,
  EXIT_GRANTS,
  EXIT_PARTICIPATION,
  ExitStatusesSchema,
  LAN,
  LanSchema,
  PASSWORD,
  PasswordSchema,
  SearchResultsSchema,
  SessionSchema,
  SHARED,
  SHARES,
  ShareSchema,
  WorktreesSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { NativeClient } from "./client.ts";
import { ExitClient } from "./exits.ts";
import { MachineSearch } from "./machine-search.ts";
import { NetworkSettingsClient } from "./network-settings.ts";
import { ProjectClient } from "./projects.ts";
import { workspaceFound } from "./search-choices.ts";
import { SharingClient } from "./sharing.ts";
import { sidebarNavigation } from "./sidebar-navigation.ts";
import { toldOn } from "./told-mirror.ts";
import { WorktreeClient } from "./worktrees.ts";

const silence = () => new Promise<Uint8Array>(() => {});
const mirrors = (answer = silence) => {
  const streams = new Map<
    string,
    { synced: boolean; error?: Error; send: (data?: Uint8Array) => void }
  >();
  const remote = {
    ...answering(answer),
    mirror(key: string, change: () => void) {
      let rows: { data: Uint8Array }[] = [];
      const stream = {
        synced: false,
        close: () => {},
        rows: () => rows,
        send(data?: Uint8Array) {
          rows = data ? [{ data }] : [];
          change();
        },
      };
      streams.set(key, stream);
      return stream;
    },
  } as unknown as Remote;
  return { remote, streams };
};

test("a silent project cannot block the next listing or occupy the write slot", async () => {
  let calls = 0;
  const projects = new ProjectClient();
  const { remote } = mirrors(async () =>
    ++calls === 1
      ? silence()
      : toBinary(WorktreesSchema, create(WorktreesSchema, { main: "next" })),
  );
  projects.attach(remote, "here");
  projects.select(true, "/first");
  const busy = projects.snapshot.pending;
  projects.select(true, "/next");
  await toldOn();
  projects.select(false);
  expect(busy).toBe(false);
  expect(calls).toBe(2);
});

test("a failed checkout refresh keeps the last answer and can be retried", async () => {
  let calls = 0;
  const client = new WorktreeClient();
  client.attach(
    mirrors(async () => {
      if (++calls === 2) throw new Error("Unreachable");
      return toBinary(WorktreesSchema, create(WorktreesSchema, { main: String(calls) }));
    }).remote,
    "here",
  );
  await client.select("/repo");
  await client.refresh();
  expect(client.snapshot.main).toBe("1");
  expect(client.snapshot.error).toContain("Unreachable");
  await client.refresh();
  expect(client.snapshot.main).toBe("3");
});

test("machine replies stream before the deadline and cancellation ignores late answers", async () => {
  let finish!: (bytes: Uint8Array) => void;
  const delayed = mirrors(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  const fast = mirrors(async () => toBinary(SearchResultsSchema, create(SearchResultsSchema)));
  const search = new MachineSearch();
  search.sync(["slow", "fast"], (key) => (key === "fast" ? fast.remote : delayed.remote));
  const seen: string[] = [];
  const stop = new AbortController();
  const pending = search.ask(["slow", "fast"], "one", "", (a) => seen.push(a.key), stop.signal);
  await toldOn();
  const early = seen.slice();
  stop.abort();
  finish(new Uint8Array());
  await pending;
  search.close();
  expect(early).toEqual(["fast"]);
  expect(seen).toEqual(["fast"]);
});

test("a silent machine times out individually", async () => {
  const search = new MachineSearch();
  search.sync(["slow"], () => mirrors().remote);
  let failure = "";
  void search.ask(
    ["slow"],
    "query",
    "",
    (a) => {
      failure = String(a.error);
    },
    undefined,
    10,
  );
  await toldOn();
  search.close();
  expect(failure).toContain("time");
});

test("a reconnect holds confirmed LAN state until sync and drops it on denied access", async () => {
  const client = new NetworkSettingsClient();
  const { remote, streams } = mirrors();
  client.attach(remote, "here");
  client.select("lan");
  const lan = streams.get(LAN)!;
  lan.synced = true;
  lan.send(toBinary(LanSchema, create(LanSchema, { enabled: true })));
  client.attach(undefined, "here");
  const offline = client.snapshot.lan;
  client.attach(remote, "here");
  const next = streams.get(LAN)!;
  next.send();
  const syncing = client.snapshot.lan;
  next.error = new Failure("forbidden", "Access denied");
  await new Promise((resolve) => setTimeout(resolve, 250));
  const denied = client.snapshot.lan;
  client.attach(undefined);
  expect(offline?.enabled).toBe(true);
  expect(syncing?.enabled).toBe(true);
  expect(denied).toBeUndefined();
});

test("a rejected security change cannot flip the last confirmed value", async () => {
  const client = new NetworkSettingsClient();
  const { remote, streams } = mirrors(async () => {
    throw new Failure("invalid", "Refused");
  });
  client.attach(remote, "here");
  client.select("lan");
  const lan = streams.get(LAN)!;
  lan.synced = true;
  lan.send(toBinary(LanSchema, create(LanSchema, { enabled: false })));
  await expect(client.lan(true)).rejects.toThrow("Refused");
  expect(client.snapshot.lan?.enabled).toBe(false);
  client.attach(undefined);
});

test("a forbidden operation leaves the Node connected and other settings available", async () => {
  const client = new NetworkSettingsClient();
  let calls = 0;
  const { remote, streams } = mirrors(async () => {
    if (++calls === 1) throw new Failure("forbidden", "Cannot rename");
    return new Uint8Array();
  });
  client.attach(remote, "here");
  try {
    client.select("lan");
    const lan = streams.get(LAN)!;
    lan.synced = true;
    lan.send(toBinary(LanSchema, create(LanSchema, { enabled: true })));
    await expect(client.rename("New")).rejects.toThrow("Cannot rename");
    expect(client.snapshot.error).toContain("Cannot rename");
    expect(client.snapshot.lan?.enabled).toBe(true);
    client.select("password");
    await client.password("");
    expect(calls).toBe(2);
  } finally {
    client.attach(undefined);
  }
});

test("denied admission clears only its rows and the password stream keeps syncing", () => {
  const client = new NetworkSettingsClient();
  const { remote, streams } = mirrors();
  client.attach(remote, "here");
  try {
    client.select("joining");
    const admission = streams.get(ADMISSION)!;
    const password = streams.get(PASSWORD)!;
    admission.synced = true;
    admission.send(new Uint8Array());
    expect(client.snapshot.methods).toHaveLength(1);
    admission.error = new Failure("forbidden", "Permanent devices only");
    admission.send();
    expect(client.snapshot.methods).toBeUndefined();
    expect(client.snapshot.error).toContain("Permanent devices only");
    expect(client.snapshot.syncing).toBe(true);
    password.synced = true;
    password.send(toBinary(PasswordSchema, create(PasswordSchema, { enabled: true })));
    expect(client.snapshot.password?.enabled).toBe(true);
    expect(client.snapshot.syncing).toBe(false);
    admission.error = undefined;
    admission.send(new Uint8Array());
    expect(client.snapshot.methods).toBeUndefined();
    client.select("lan");
    expect(streams.has(LAN)).toBe(true);
  } finally {
    client.attach(undefined);
  }
});

test("a missing share and a denied incoming list leave outgoing shares live", async () => {
  const client = new SharingClient();
  const { remote, streams } = mirrors(async () => {
    throw new Failure("not_found", "No such share");
  });
  client.attach(remote, "here");
  try {
    client.select(true);
    const outgoing = streams.get(SHARES)!;
    const incoming = streams.get(SHARED)!;
    outgoing.synced = true;
    incoming.synced = true;
    outgoing.send(new Uint8Array());
    incoming.send(new Uint8Array());
    await expect(client.revoke(new Uint8Array(16))).rejects.toThrow("No such share");
    expect(client.snapshot.error).toContain("No such share");
    expect(client.snapshot.shared).toHaveLength(1);
    incoming.error = new Failure("denied", "No incoming access");
    incoming.send();
    expect(client.snapshot.shared).toHaveLength(0);
    expect(client.snapshot.shares).toHaveLength(1);
    outgoing.send();
    expect(client.snapshot.shares).toHaveLength(0);
  } finally {
    client.attach(undefined);
  }
});

test("a refused Exit mutation and a denied grant list leave participation live", async () => {
  const client = new ExitClient();
  const { remote, streams } = mirrors(async () => new Uint8Array());
  Object.assign(remote, {
    command: async () => ({ accepted: false, code: "forbidden", message: "Cannot revoke" }),
  });
  client.attach(remote, "here");
  try {
    client.select("lending");
    const grants = streams.get(EXIT_GRANTS)!;
    const participation = streams.get(EXIT_PARTICIPATION)!;
    grants.synced = true;
    participation.synced = true;
    grants.send(new Uint8Array());
    await expect(client.revoke(new Uint8Array(16))).rejects.toThrow("Cannot revoke");
    expect(client.snapshot.grants).toHaveLength(1);
    grants.error = new Failure("permission_denied", "Cannot list grants");
    grants.send();
    expect(client.snapshot.grants).toHaveLength(0);
    participation.send(new Uint8Array());
    expect(client.snapshot.participation).toBeDefined();
  } finally {
    client.attach(undefined);
  }
});

test("loss of Node access immediately clears Exit participation and grants", () => {
  for (const code of ["revoked", "unauthorized"]) {
    const client = new ExitClient();
    const { remote, streams } = mirrors(async () => new Uint8Array());
    client.attach(remote, "here");
    try {
      client.select("lending");
      const grants = streams.get(EXIT_GRANTS)!;
      const participation = streams.get(EXIT_PARTICIPATION)!;
      grants.synced = true;
      participation.synced = true;
      grants.send(new Uint8Array());
      participation.send(new Uint8Array());
      expect(client.snapshot.participation).toBeDefined();
      grants.error = new Failure(code, "Access ended");
      grants.send();
      expect(client.snapshot.grants).toHaveLength(0);
      expect(client.snapshot.participation).toBeUndefined();
      participation.send(new Uint8Array());
      expect(client.snapshot.participation).toBeUndefined();
    } finally {
      client.attach(undefined);
    }
  }
});

test("sharing keeps a disconnected list, honors a synced deletion and clears on node switch", () => {
  const client = new SharingClient();
  const { remote, streams } = mirrors();
  client.attach(remote, "here");
  client.select(true);
  const data = toBinary(ShareSchema, create(ShareSchema));
  const shares = streams.get(SHARES)!;
  shares.synced = true;
  shares.send(data);
  client.attach(undefined, "here");
  const held = client.snapshot.shares.length;
  client.attach(remote, "here");
  const next = streams.get(SHARES)!;
  next.synced = true;
  next.send();
  expect(client.snapshot.shares).toHaveLength(0);
  next.send(data);
  client.attach(remote, "away");
  expect(client.snapshot.shares).toHaveLength(0);
  client.attach(undefined);
  expect(held).toBe(1);
});

test("leaving exits releases subscriptions without erasing the last poll", async () => {
  const client = new ExitClient();
  const { remote } = mirrors(async () =>
    toBinary(ExitStatusesSchema, create(ExitStatusesSchema, { exits: [{ id: "ok" }] })),
  );
  client.attach(remote, "here");
  client.select("exits");
  await toldOn();
  client.select(undefined);
  const held = client.snapshot.statuses;
  client.attach(undefined);
  expect(held[0]?.id).toBe("ok");
  expect(client.snapshot.statuses).toHaveLength(0);
});

test("usage reopens immediately without borrowing another machine's hours", async () => {
  const state = State.open,
    kept = KeptDevice.open;
  const net = new SyntheticNetwork([
    { sessions: 6, projects: 1, running: 0 },
    { sessions: 2, projects: 1, running: 0 },
  ]);
  net.install(State, KeptDevice);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    client.watchUsage(true);
    for (let i = 0; i < 50 && client.snapshot.hours?.length !== 6; i++) await toldOn();
    expect(client.snapshot.hours).toHaveLength(6);
    client.watchUsage(false);
    client.watchUsage(true);
    expect(client.snapshot.hours).toHaveLength(6);
    await client.selectNode(net.nodes[1]!.key);
    expect(client.snapshot.hours?.length === 6).toBe(false);
  } finally {
    await client.close();
    Object.assign(State, { open: state });
    Object.assign(KeptDevice, { open: kept });
  }
});

test("single title updates preserve unrelated sidebar and workspace results across thousands of sessions", () => {
  const nodes = ["here", "away"].map((key) => ({
    key,
    name: key,
    resource: key,
    requests: [],
    projects: [],
    sessions: Array.from({ length: 1850 }, (_, i) =>
      create(SessionSchema, {
        id: String(i),
        title: `test ${i}`,
        cwd: `/repo/${i % 40}`,
        createdMs: BigInt(i),
      }),
    ),
  }));
  let sidebar = sidebarNavigation(nodes, "here");
  let found = workspaceFound(nodes, "here", "test", "Untitled");
  const oldProject = sidebar.projects.find((p) => p.id === "/repo/1");
  const oldRow = sidebar.projects.find((p) => p.id === "/repo/0")!.conversations[0];
  const other = found.machines[1];
  const costs: number[] = [],
    queries: number[] = [];
  for (let i = 0; i < 35; i++) {
    const node = nodes[0]!;
    const list = node.sessions.slice();
    list[0] = { ...list[0]!, title: `changed ${i}` };
    nodes[0] = { ...node, sessions: list };
    const t = performance.now();
    sidebar = sidebarNavigation(nodes, "here", sidebar);
    const split = performance.now();
    found = workspaceFound(nodes, "here", "test", "Untitled", found);
    const end = performance.now();
    if (i >= 5) {
      costs.push(split - t);
      queries.push(end - split);
    }
  }
  const report = (name: string, list: number[]) => {
    list.sort((a, b) => a - b);
    console.log(
      `PAGE_BENCH ${name} rows=3700 n=30 median_ms=${list[15]!.toFixed(3)} p95_ms=${list[28]!.toFixed(3)}`,
    );
  };
  report("sidebar", costs);
  report("workspace", queries);
  const project = sidebar.projects.find((p) => p.id === "/repo/0")!;
  expect(project.conversations.at(-1)?.title).toBe("changed 34");
  expect(found.machines[0]!.conversations).toHaveLength(1849);
  expect(project.conversations[0] === oldRow).toBe(true);
  expect(sidebar.projects.find((p) => p.id === "/repo/1") === oldProject).toBe(true);
  expect(found.machines[1] === other).toBe(true);
});
