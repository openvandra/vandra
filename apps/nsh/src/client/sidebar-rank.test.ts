import { create } from "@bufbuild/protobuf";
import { SessionSchema, sessionUri, TurnOutcomeSchema, TurnStatus } from "@vandra/app";
import { expect, test } from "nsh/test";
import { sidebarNavigation, syncSidebarSeen } from "./sidebar-navigation.ts";
import { SidebarSeenStore } from "./sidebar-seen.ts";

test("equal project times ignore mirror arrival order across reconnects", () => {
  const sessions = ["z", "a", "b"].map((id) =>
    create(SessionSchema, { id, cwd: "/app", createdMs: 2n }),
  );
  const node = {
    key: "local",
    resource: "",
    name: "Example",
    sessions,
    projects: [],
    requests: [],
  };
  const one = sidebarNavigation([node], node.key);
  const two = sidebarNavigation([{ ...node, sessions: sessions.slice().reverse() }], node.key, one);
  const ids = (tree: typeof one) => tree.projects[0]!.conversations.map((row) => row.id);
  expect(ids(two)).toEqual(ids(one));
  expect(ids(one)).toEqual(["a", "b", "z"]);
});

test("a new row and its confirmation leave existing siblings in place", () => {
  const make = (id: string, createdMs: bigint) =>
    create(SessionSchema, { id, createdMs, cwd: "/routes" });
  const sessions = [make("b", 10n), make("a", 10n), make("c", 4n)];
  const node = {
    key: "local",
    resource: "",
    name: "Example",
    sessions,
    projects: [],
    requests: [],
  };
  const initial = sidebarNavigation([node], node.key);
  const before = initial.projects[0]!.conversations;
  const created = make("fresh", 11n);
  const append = (next: typeof created) => [{ ...node, sessions: [...sessions, next] }];
  const first = sidebarNavigation(append(created), node.key, initial);
  const confirmed = sidebarNavigation(
    append({ ...created, title: "Review", activeMs: 80n }),
    node.key,
    first,
  );
  for (const tree of [first, confirmed]) {
    const rows = tree.projects[0]!.conversations;
    expect(rows.map((r) => r.id)).toEqual(["fresh", "a", "b", "c"]);
    expect(rows.slice(1).every((r, i) => r === before[i])).toBe(true);
  }
  expect(confirmed.projects[0]!.conversations[0]!.title).toBe("Review");
});

test("incremental stops use the same tie break as fresh builds, including across Nodes", () => {
  const node = (key: string, ids: string[], cwd: string) => ({
    key,
    resource: key,
    name: key,
    projects: [],
    requests: [],
    sessions: ids.map((id) => create(SessionSchema, { id, createdMs: 10n, cwd })),
  });
  const main = node("z", ["b", "a", "c"], "/routes");
  const left = node("a", ["z", "a"], "");
  const right = node("b", ["c", "a"], "");
  const nodes = [main, left, right];
  const initial = sidebarNavigation(nodes, "z");
  const next = [
    { ...main, sessions: main.sessions.map((s, i) => (i === 2 ? s : { ...s, stoppedMs: 20n })) },
    right,
    left,
  ];
  const live = sidebarNavigation([next[0]!, left, right], "z", initial);
  const reloaded = sidebarNavigation(next, "z");
  const remotePrimary = sidebarNavigation(next, "a");
  const owners = (nav: typeof live) => nav.loose.map((row) => nav.targets.get(row.id));
  expect(owners(remotePrimary)).toEqual(owners(live));
  for (const nav of [live, reloaded]) {
    expect(nav.projects[0]!.conversations.map((row) => row.id)).toEqual(["a", "b", "c"]);
    expect(nav.loose.map((row) => row.id)).toEqual(["a:a", "b:a", "b:c", "a:z"]);
  }
});

test("a child stop ranks its siblings only, including after a missing parent is restored", () => {
  const parent = "aaaaaaaaaaaaaaaaaaaaaaaaaa";
  const resource = "0102030405060708090a0b0c0d0e0f10";
  const uri = sessionUri(new Uint8Array(32).fill(17), resource, parent);
  const root = create(SessionSchema, { id: parent, cwd: "/routes", createdMs: 1n });
  const node = {
    key: "local",
    resource,
    name: "Example",
    projects: [],
    requests: [],
    sessions: [
      root,
      create(SessionSchema, { id: "other", cwd: root.cwd, createdMs: 3n }),
      ...["x", "y"].map((id, i) =>
        create(SessionSchema, { id, cwd: "/elsewhere", parent: uri, createdMs: BigInt(i + 1) }),
      ),
    ],
  };
  const initial = sidebarNavigation([node], node.key);
  const done = {
    ...node,
    sessions: node.sessions.map((s) => (s.id === "x" ? { ...s, stoppedMs: 30n } : s)),
  };
  const after = sidebarNavigation([done], node.key, initial);
  const hidden = sidebarNavigation(
    [{ ...done, sessions: [{ ...root, unlisted: true }, ...done.sessions.slice(1)] }],
    node.key,
    after,
  );
  expect(hidden.projects[0]!.conversations.map((row) => row.id)).toEqual(["x", "y"]);
  const restored = sidebarNavigation([done], node.key, hidden);
  for (const nav of [after, restored]) {
    const rows = nav.projects[0]!.conversations;
    expect(rows.map((r) => r.id)).toEqual(["other", parent]);
    expect(rows[1]!.children?.map((r) => r.id)).toEqual(["x", "y"]);
  }
});

test("selecting among thousands reuses the tree and clearing unread updates just one row", () => {
  const node = {
    key: "local",
    resource: "",
    name: "Example",
    projects: [],
    requests: [],
    sessions: Array.from({ length: 3700 }, (_, i) =>
      create(SessionSchema, { id: String(i), createdMs: BigInt(i + 1), cwd: "/routes" }),
    ),
  };
  const store = new SidebarSeenStore();
  const seen = { store, network: "net-1", activeWindow: true };
  syncSidebarSeen([node], node.key, undefined, seen);
  const first = sidebarNavigation([node], node.key, undefined, undefined, seen);
  for (let i = 0; i < 50; i++) {
    syncSidebarSeen([node], node.key, String(i), seen);
    expect(sidebarNavigation([node], node.key, first, String(i), seen) === first).toBe(true);
  }
  const sessions = node.sessions.slice();
  sessions[8] = create(SessionSchema, {
    ...sessions[8]!,
    stoppedMs: 5000n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  const updated = { ...node, sessions };
  syncSidebarSeen([updated], node.key, "0", seen);
  const stop = sidebarNavigation([updated], node.key, first, "0", seen);
  syncSidebarSeen([updated], node.key, "8", seen);
  const read = sidebarNavigation([updated], node.key, stop, "8", seen);
  const before = stop.projects[0]!.conversations;
  const after = read.projects[0]!.conversations;
  expect(before[0]!.status).toBe("unread");
  expect(after[0]!.status).toBeUndefined();
  expect(after.filter((row, i) => row !== before[i])).toHaveLength(1);
  expect(after.every((row, i) => row.id === before[i]!.id)).toBe(true);
});
