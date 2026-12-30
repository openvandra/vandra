import { create } from "@bufbuild/protobuf";
import {
  BackgroundTaskSchema,
  ElsewhereSchema,
  ProjectSchema,
  RequestSchema,
  RetrySchema,
  SessionSchema,
  SessionState,
  TurnOutcomeSchema,
  TurnStatus,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { navigation } from "./navigation.ts";
import { sidebarNavigation, syncSidebarSeen } from "./sidebar-navigation.ts";
import { SidebarSeenStore } from "./sidebar-seen.ts";

test("worktrees share their project while scratch and unlisted sessions stay out", () => {
  const result = navigation(
    [
      create(SessionSchema, {
        id: "tree",
        cwd: "/synthetic/worktree",
        checkout: "/synthetic/project",
        state: SessionState.RUNNING,
      }),
      create(SessionSchema, { id: "scratch", cwd: "/synthetic/scratch", scratch: true }),
      create(SessionSchema, { id: "hidden", cwd: "/synthetic/hidden", unlisted: true }),
    ],
    [create(ProjectSchema, { path: "/synthetic/empty" })],
  );
  expect(result.projects.map((p) => p.path)).toEqual(["/synthetic/empty", "/synthetic/project"]);
  expect(result.projects[1].conversations[0].status).toBe("running");
  expect(result.loose.map((s) => s.id)).toEqual(["scratch"]);
});

test("removed projects stay hidden until new activity or an active request brings them back", () => {
  const project = create(ProjectSchema, { path: "/synthetic/project", hidden: true, addedMs: 20n });
  const old = create(SessionSchema, {
    id: "old",
    cwd: project.path,
    createdMs: 10n,
    state: SessionState.IDLE,
  });
  expect(navigation([old], [project]).projects).toHaveLength(0);
  const fresh = create(SessionSchema, { ...old, activeMs: 30n });
  expect(navigation([fresh], [project]).projects).toHaveLength(1);
  const running = create(SessionSchema, {
    ...old,
    elsewhere: create(ElsewhereSchema, { busy: true }),
  });
  expect(navigation([running], [project]).projects[0].conversations[0].status).toBe("running");
});

test("picker activity follows project addition and listed conversation creation", () => {
  const path = "/synthetic/project";
  const saved = [create(ProjectSchema, { path, addedMs: 20n })];
  const sessions = [
    create(SessionSchema, {
      id: "worktree",
      cwd: "/synthetic/tree",
      checkout: path,
      createdMs: 30n,
      activeMs: 90n,
    }),
    create(SessionSchema, { id: "unlisted", cwd: path, createdMs: 100n, unlisted: true }),
    create(SessionSchema, { id: "scratch", cwd: path, createdMs: 110n, scratch: true }),
  ];
  expect(navigation(sessions, saved).projects[0].active).toBe(30);
  expect(navigation([], saved).projects[0].active).toBe(20);
});

test("conversations go by when each last stopped, not by what one does while it runs", () => {
  const session = (id: string, createdMs: bigint, stoppedMs: bigint, activeMs: bigint) =>
    create(SessionSchema, { id, cwd: "/synthetic", createdMs, stoppedMs, activeMs });
  const { projects } = navigation(
    [
      session("running", 10n, 20n, 90n),
      session("stopped", 5n, 40n, 40n),
      session("new", 30n, 0n, 30n),
    ],
    [],
  );
  expect(projects[0].conversations.map((row) => row.id)).toEqual(["stopped", "new", "running"]);
});

test("sidebar rows request drawn agent icons instead of hardcoded Robot01 and expose per-row agents map", () => {
  const s1 = create(SessionSchema, {
    id: "s-claude",
    cwd: "/synthetic/app",
    agent: "claude",
    title: "Checkout",
  });
  const s2 = create(SessionSchema, {
    id: "s-codex",
    cwd: "/synthetic/app",
    agent: "codex",
    title: "Alerts",
  });
  const s3 = create(SessionSchema, {
    id: "s-pi",
    cwd: "/synthetic/scratch",
    scratch: true,
    agent: "pi",
    title: "Scratch",
  });
  const s4 = create(SessionSchema, {
    id: "s-remote",
    cwd: "/srv/api",
    agent: "agy",
    title: "Remote job",
  });

  const nav = navigation([s1, s2, s3], []);
  for (const row of [...nav.projects[0]!.conversations, ...nav.loose]) {
    expect(row.drawnIcon).toBe(true);
    expect("icon" in row).toBe(false);
  }

  const sidebar = sidebarNavigation(
    [
      {
        key: "local",
        resource: "0102030405060708090a0b0c0d0e0f10",
        name: "mac-studio",
        sessions: [s1, s2, s3],
        projects: [],
        requests: [],
      },
      {
        key: "remote",
        resource: "1112131415161718191a1b1c1d1e1f20",
        name: "linux-box",
        sessions: [s4],
        projects: [],
        requests: [],
      },
    ],
    "local",
  );
  expect(sidebar.agents.get("s-claude")).toBe("claude");
  expect(sidebar.agents.get("s-codex")).toBe("codex");
  expect(sidebar.agents.get("s-pi")).toBe("pi");
  expect(sidebar.agents.get("remote:s-remote")).toBe("agy");
});

test("3700 sessions build sidebar navigation with drawnIcon and agents map quickly", () => {
  const kinds = ["claude", "codex", "agy", "pi", "custom-unknown"];
  const sessions = Array.from({ length: 3700 }, (_, i) =>
    create(SessionSchema, {
      id: `s-${i}`,
      cwd: `/synthetic/proj-${i % 25}`,
      agent: kinds[i % kinds.length]!,
      title: `Task ${i}`,
      createdMs: BigInt(10000 - i),
    }),
  );
  const t0 = Date.now();
  const sidebar = sidebarNavigation(
    [
      {
        key: "local",
        resource: "0102030405060708090a0b0c0d0e0f10",
        name: "mac-studio",
        sessions,
        projects: [],
        requests: [],
      },
    ],
    "local",
  );
  const ms = Date.now() - t0;
  expect(sidebar.agents.size).toBe(3700);
  expect(sidebar.agents.get("s-0")).toBe("claude");
  expect(sidebar.agents.get("s-4")).toBe("custom-unknown");
  expect(ms).toBeLessThan(500);
});

test("sidebar passes through the stop time and keeps pending work visible", () => {
  const cwd = "/synthetic/app";
  const done = create(SessionSchema, {
    id: "done",
    stoppedMs: 456n,
    cwd,
    state: SessionState.IDLE,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  const noTurns = create(SessionSchema, { id: "no-turns", cwd, state: SessionState.IDLE });
  const running = create(SessionSchema, {
    id: "running",
    cwd,
    state: SessionState.RUNNING,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  const failed = create(SessionSchema, {
    id: "failed",
    cwd,
    state: SessionState.IDLE,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.FAILED }),
  });
  const cancelled = create(SessionSchema, {
    id: "cancelled",
    cwd,
    state: SessionState.IDLE,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.CANCELLED }),
  });
  const waiting = create(SessionSchema, {
    id: "waiting",
    cwd,
    state: SessionState.IDLE,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  const busyElsewhere = create(SessionSchema, {
    id: "elsewhere",
    cwd,
    state: SessionState.IDLE,
    elsewhere: create(ElsewhereSchema, { busy: true }),
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  const retrying = create(SessionSchema, {
    id: "retrying",
    cwd,
    state: SessionState.IDLE,
    retry: create(RetrySchema, { attempt: 1 }),
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  const bg = create(SessionSchema, {
    id: "bg",
    cwd,
    state: SessionState.IDLE,
    background: [create(BackgroundTaskSchema, { task: "t1", title: "build" })],
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  const nav = navigation(
    [done, noTurns, running, failed, cancelled, waiting, busyElsewhere, retrying, bg],
    [],
    [create(RequestSchema, { id: "req-1", sessionId: "waiting" })],
  );
  const byId = new Map(nav.projects[0]!.conversations.map((r) => [r.id, r]));
  expect(byId.get("done")?.stoppedMs).toBe(456);
  expect(byId.get("no-turns")?.stoppedMs).toBe(0);
  expect(byId.get("no-turns")?.keepVisible).toBe(true);
  expect(byId.get("done")?.keepVisible).toBe(false);
  expect(byId.get("cancelled")?.status).toBeUndefined();
  expect(byId.get("failed")?.status).toBe("error");
  expect(byId.get("waiting")?.status).toBe("waiting");
  for (const id of ["running", "elsewhere", "retrying", "bg"]) {
    expect(byId.get(id)?.status).toBe("running");
  }
  const watch = (attention: string) =>
    create(SessionSchema, { id: "watch", watches: [{ attention, hold: true }] });
  expect(navigation([watch("")], []).loose[0]!.status).toBe("running");
  expect(navigation([watch("Review")], []).loose[0]!.status).toBe("waiting");
});

test("new replies are unread until opened, including across a request and a rebuild", () => {
  const id = `${"a".repeat(24)}ba`;
  const session = create(SessionSchema, { id, state: SessionState.RUNNING });
  const node = {
    key: "local",
    resource: "",
    name: "Example",
    projects: [],
    requests: [],
    sessions: [session],
  };
  const store = new SidebarSeenStore();
  const seen = { store, network: "net-1", activeWindow: true };
  syncSidebarSeen([{ ...node }], node.key, undefined, seen);
  let nav = sidebarNavigation([{ ...node }], node.key, undefined, undefined, seen);
  const reply = create(SessionSchema, {
    id,
    stoppedMs: 123n,
    state: SessionState.IDLE,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  node.sessions = [reply];
  syncSidebarSeen([{ ...node }], node.key, undefined, seen);
  nav = sidebarNavigation([{ ...node }], node.key, nav, undefined, seen);
  expect(nav.loose[0]!.status).toBe("unread");
  const withReq = [{ ...node, requests: [create(RequestSchema, { sessionId: reply.id })] }];
  syncSidebarSeen(withReq, node.key, undefined, seen);
  nav = sidebarNavigation(withReq, node.key, nav, undefined, seen);
  expect(nav.loose[0]!.status).toBe("waiting");
  syncSidebarSeen([{ ...node, projects: [] }], node.key, undefined, seen);
  nav = sidebarNavigation([{ ...node, projects: [] }], node.key, nav, undefined, seen);
  expect(nav.loose[0]!.status).toBe("unread");
  syncSidebarSeen([node], node.key, undefined, seen);
  nav = sidebarNavigation([node], node.key, nav, undefined, seen);
  syncSidebarSeen([node], node.key, reply.id, seen);
  nav = sidebarNavigation([node], node.key, nav, reply.id, seen);
  expect(nav.loose[0]!.status).toBeUndefined();
  syncSidebarSeen([node], node.key, undefined, seen);
  expect(
    sidebarNavigation([node], node.key, nav, undefined, seen).loose[0]!.status,
  ).toBeUndefined();
});

test("updating 1 of 3700 sessions reuses the other 3699 cached navigation rows", () => {
  const sessions = Array.from({ length: 3700 }, (_, i) =>
    create(SessionSchema, {
      id: `s-${i}`,
      cwd: `/synthetic/proj-${i % 20}`,
      agent: "claude",
      title: `Task ${i}`,
      state: SessionState.IDLE,
      lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
      createdMs: BigInt(10000 - i),
    }),
  );
  const first = navigation(sessions, []);
  const firstRows = new Map(
    first.projects.flatMap((p) => p.conversations.map((r) => [r.id, r] as const)),
  );
  const updated = sessions.slice();
  updated[123] = create(SessionSchema, {
    ...sessions[123]!,
    state: SessionState.RUNNING,
  });
  const second = navigation(updated, []);
  let reusedCount = 0;
  let rebuiltCount = 0;
  for (const p of second.projects) {
    for (const r of p.conversations) {
      if (firstRows.get(r.id) === r) reusedCount++;
      else rebuiltCount++;
    }
  }
  expect(rebuiltCount).toBe(1);
  expect(reusedCount).toBe(3699);
});
