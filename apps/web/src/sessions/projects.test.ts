import { create } from "@bufbuild/protobuf";
import {
  PastSessionSchema,
  ProjectSchema,
  RequestSchema,
  SessionSchema,
  SessionState,
  TurnOutcomeSchema,
  TurnStatus,
} from "@vandra/app";
import { describe, expect, it } from "vitest";
import type { AppConversation } from "@/components/agent-app/agent-app-sidebar";
import {
  archivable,
  draftTitle,
  emptiedByNesting,
  fewerChildren,
  fitsTitle,
  looseOf,
  nestUnder,
  pastAtHome,
  pastIn,
  pastWithoutDirectory,
  projectsOf,
  resumeCommand,
  sessionHeading,
  sessionStatus,
  sessionTitle,
  unlistedOf,
  waitingSessions,
  withArchived,
} from "./projects.ts";

const added = (...paths: string[]) => paths.map((path) => create(ProjectSchema, { path }));

const session = (id: string, cwd: string, createdMs: number, extra = {}) =>
  create(SessionSchema, { id, cwd, createdMs: BigInt(createdMs), title: id, ...extra });

it("distinguishes unbound native sessions and preserves native and manual titles", () => {
  const base = { nativeTerminal: true, cwd: "/work/orchard", title: "Antigravity CLI terminal" };
  const a = create(SessionSchema, { ...base, id: "aaaaaa1" });
  const b = create(SessionSchema, { ...base, id: "bbbbbb2" });
  const user = "alex";
  const home = { ...a, cwd: `/home/${user}` };
  expect(sessionHeading(home)).toEqual({ title: "alex · aaaaaa", maskedTitle: "*** · aaaaaa" });
  expect(sessionHeading({ ...home, named: true, title: "My terminal" })).toEqual({
    title: "My terminal",
  });
  expect(sessionHeading({ ...home, branch: "feature" })).toEqual({ title: "feature · aaaaaa" });
  expect(sessionTitle(a)).toBe("orchard · aaaaaa");
  expect(sessionTitle(b)).toBe("orchard · bbbbbb");
  expect(sessionTitle({ ...a, named: true })).toBe(base.title);
  expect(sessionTitle({ ...a, native: "saved", title: "Plan harvest" })).toBe("Plan harvest");
});

describe("conversations opened only to read", () => {
  it("stay out of the lists, their past entries standing for them", () => {
    const sessions = [
      session("read", "/w", 2, { unlisted: true }),
      session("kept", "/w", 1),
      session("home", "/h", 3, { unlisted: true, home: true }),
    ];
    expect(projectsOf(sessions, new Set()).map((p) => p.conversations.map((c) => c.id))).toEqual([
      ["kept"],
    ]);
    expect(looseOf(sessions, new Set())).toEqual([]);
    const entry = (id: string, cwd: string, s: string, extra = {}) =>
      create(PastSessionSchema, { id, cwd, session: s, updatedMs: 1n, ...extra });
    const history = [
      entry("p1", "/w", "read"),
      entry("p2", "/w", "kept"),
      entry("p3", "/h", "home", { home: true }),
    ];
    expect(pastIn(history, "/w", unlistedOf(sessions)).map((h) => h.id)).toEqual(["p1"]);
    expect(pastAtHome(history, unlistedOf(sessions)).map((h) => h.id)).toEqual(["p3"]);
  });
});

describe("projects", () => {
  it("group sessions by directory, the latest activity first", () => {
    const projects = projectsOf(
      [session("a", "/w", 1), session("b", "/v", 2), session("c", "/w", 3)],
      new Set(),
      added("/new", "/v"),
    );
    expect(projects.map((p) => [p.path, p.conversations.map((c) => c.id)])).toEqual([
      ["/w", ["c", "a"]],
      ["/v", ["b"]],
      ["/new", []],
    ]);
  });

  it("count a project as active when it was added", () => {
    const projects = projectsOf([session("a", "/w", 5)], new Set(), [
      create(ProjectSchema, { path: "/w", addedMs: 1n }),
      create(ProjectSchema, { path: "/new", addedMs: 9n }),
    ]);
    expect(projects.map((p) => p.path)).toEqual(["/new", "/w"]);
  });

  it("leave unlisted sessions out", () => {
    const all = [
      session("a", "/w", 1),
      session("b", "/w", 2, { unlisted: true }),
      session("c", "/s", 3, { scratch: true }),
      session("d", "/t", 4, { scratch: true, unlisted: true }),
    ];
    expect(projectsOf(all, new Set()).map((p) => p.conversations.map((c) => c.id))).toEqual([
      ["a"],
    ]);
    expect(looseOf(all, new Set()).map((c) => c.id)).toEqual(["c"]);
  });

  it("offer archive for idle sessions and running sessions needing confirmation", () => {
    const idle = { state: SessionState.IDLE };
    expect(archivable(session("a", "/w", 1, { ...idle, native: "n" }))).toBe(true);
    expect(archivable(session("b", "/w", 1, idle))).toBe(true);
    expect(archivable(session("c", "/w", 1, { native: "n", state: SessionState.RUNNING }))).toBe(
      true,
    );
    expect(archivable(session("d", "/w", 1, { state: SessionState.CANCELLING }))).toBe(true);
    expect(archivable(undefined)).toBe(false);
  });

  it("go on in the agent's terminal from their directory", () => {
    const s = session("a", "/w/my project", 1, { native: "abc-123" });
    expect(resumeCommand(s, "claude --resume {id}")).toBe(
      "cd '/w/my project' && claude --resume abc-123",
    );
    expect(resumeCommand(session("b", "/w", 1, { native: "x" }), "codex resume {id}")).toBe(
      "cd /w && codex resume x",
    );
    expect(resumeCommand(session("c", "/w", 1), "claude --resume {id}")).toBe("");
    expect(resumeCommand(s, "")).toBe("");
  });

  it("take titles the Node takes", () => {
    expect(fitsTitle("Plant pears")).toBe(true);
    expect(fitsTitle("")).toBe(false);
    expect(fitsTitle("é".repeat(101))).toBe(false);
  });

  it("list history directories alongside added ones and sessions by activity", () => {
    const past = (id: string, cwd: string, updatedMs: number, session = "") =>
      create(PastSessionSchema, { id, cwd, updatedMs: BigInt(updatedMs), session });
    const sessions = [session("a", "/w", 5), session("s", "/n/s", 9, { scratch: true })];
    const history = [
      past("h1", "/old", 6),
      past("h2", "/recent", 7),
      past("h3", "/n/s", 10),
      past("h4", "/w", 2, "a"),
    ];
    expect(
      projectsOf(sessions, new Set(), added("/quiet", "/old"), history).map((p) => p.path),
    ).toEqual(["/recent", "/old", "/w", "/quiet"]);
    expect(pastIn([...history, past("h5", "/w", 3)], "/w").map((h) => h.id)).toEqual(["h5"]);
  });

  it("include history projects, deduplicating checkouts and excluding home", () => {
    const past = (id: string, cwd: string, updatedMs: number, extra = {}) =>
      create(PastSessionSchema, { id, cwd, updatedMs: BigInt(updatedMs), ...extra });
    const sessions = [session("a", "/w", 5), session("s", "/n/s", 9, { scratch: true })];
    const history = [
      past("h1", "/old", 1),
      past("h2", "/recent", 7),
      past("h3", "/n/s", 10),
      past("h4", "/w", 8),
      past("h5", "/home/me", 9, { home: true }),
      past("h6", "/r/.wt/x", 6, { checkout: "/r" }),
      past("h7", "/recent", 2),
    ];
    expect(projectsOf(sessions, new Set(), [], history).map((p) => p.path)).toEqual([
      "/w",
      "/recent",
      "/r",
      "/old",
    ]);
  });

  it("ignores gone history without dropping other projects or bumping their activity", () => {
    const history = [
      create(PastSessionSchema, { cwd: "/work/past", updatedMs: 3n }),
      create(PastSessionSchema, { cwd: "/work/recent", updatedMs: 4n }),
      ...["/work/live", "/work/added", "/work/past", "/work/gone"].map((cwd) =>
        create(PastSessionSchema, { cwd, updatedMs: 100n, gone: true }),
      ),
      create(PastSessionSchema, {
        cwd: "/trees/gone",
        checkout: "/work/repo",
        updatedMs: 200n,
        gone: true,
      }),
    ];
    expect(
      projectsOf(
        [session("live", "/work/live", 1)],
        new Set(),
        [create(ProjectSchema, { path: "/work/added", addedMs: 2n })],
        history,
      ).map((p) => [p.path, p.conversations.map((s) => s.id)]),
    ).toEqual([
      ["/work/recent", []],
      ["/work/past", []],
      ["/work/added", []],
      ["/work/live", ["live"]],
    ]);
  });

  it("keeps gone rows in project and home history", () => {
    const history = [
      create(PastSessionSchema, { id: "dir", cwd: "/work/gone", gone: true }),
      create(PastSessionSchema, {
        id: "tree",
        cwd: "/trees/gone",
        checkout: "/work/gone",
        updatedMs: 2n,
        gone: true,
      }),
      create(PastSessionSchema, { id: "home", home: true, gone: true }),
    ];
    expect(pastIn(history, "/work/gone").map((h) => h.id)).toEqual(["tree", "dir"]);
    expect(pastAtHome(history).map((h) => h.id)).toEqual(["home"]);
  });

  it("keeps a project removed from the sidebar among every project known", () => {
    const path = "/work/repo";
    const history = [
      create(PastSessionSchema, { cwd: "/trees/old", checkout: path, updatedMs: 20n }),
    ];
    const removed = [create(ProjectSchema, { path, hidden: true, addedMs: 100n })];
    // The sidebar's: out of it with its conversations from before, back
    // with one started after or one at work.
    const before = session("before", "/trees/before", 10, { checkout: path });
    expect(projectsOf([before], new Set(), removed)).toEqual([]);
    expect(projectsOf([before], new Set(["before"]), removed).map((p) => p.path)).toEqual([path]);
    const after = session("after", "/trees/after", 200, { checkout: path });
    expect(
      projectsOf([before, after], new Set(), removed).map((p) => [
        p.path,
        p.conversations.map((c) => c.id),
      ]),
    ).toEqual([[path, ["after"]]]);
    // And one from before that ran again since, its turn over.
    const again = session("again", "/trees/again", 10, { checkout: path, activeMs: 150n });
    expect(projectsOf([before, again], new Set(), removed).map((p) => p.path)).toEqual([path]);
    // Every project known: still there, from its history or its row alone.
    expect(projectsOf([], new Set(), removed, history).map((p) => p.path)).toEqual([path]);
    expect(projectsOf([], new Set(), removed, []).map((p) => p.path)).toEqual([path]);
  });

  it("does not use removal time as project activity while a session keeps it visible", () => {
    const sessions = [session("older", "/old", 1), session("newer", "/new", 2)];
    expect(
      projectsOf(sessions, new Set(["older"]), [
        create(ProjectSchema, { path: "/old", hidden: true, addedMs: 100n }),
      ]).map((p) => p.path),
    ).toEqual(["/new", "/old"]);
  });

  it("excludes scratch history by directory or bound session, even when unlisted", () => {
    const sessions = [
      session("scratch", "/scratch/task", 1, { scratch: true, unlisted: true }),
      session("live-scratch", "/scratch/live", 2, { scratch: true }),
    ];
    const history = [
      create(PastSessionSchema, { cwd: "/scratch/task" }),
      create(PastSessionSchema, { cwd: "/scratch/live" }),
      create(PastSessionSchema, { cwd: "/trees/task", checkout: "/scratch/task" }),
      create(PastSessionSchema, { cwd: "/other", session: "scratch" }),
      create(PastSessionSchema, { cwd: "/elsewhere", session: "live-scratch" }),
    ];
    expect(projectsOf(sessions, new Set(), [], history)).toEqual([]);
  });

  it("leave out sessions in no project, which are listed on their own", () => {
    const sessions = [
      session("a", "/w", 1),
      session("s1", "/n/s1", 2, { scratch: true }),
      session("s2", "/n/s2", 3, { scratch: true }),
    ];
    expect(projectsOf(sessions, new Set()).map((p) => p.path)).toEqual(["/w"]);
    expect(looseOf(sessions, new Set()).map((c) => c.id)).toEqual(["s2", "s1"]);
  });

  it("put a repository's worktrees in its project, and the home directory in none", () => {
    const past = (id: string, cwd: string, extra = {}) =>
      create(PastSessionSchema, { id, cwd, updatedMs: 1n, ...extra });
    const sessions = [
      session("m", "/r", 1),
      session("w", "/r/.wt/x", 2, { checkout: "/r" }),
      session("h", "/home/me", 3, { home: true }),
    ];
    const history = [
      past("p1", "/elsewhere/y/r", { checkout: "/r" }),
      past("p2", "/home/me", { home: true }),
      past("p3", "/r"),
    ];
    const projects = projectsOf(sessions, new Set(), [], history);
    expect(projects.map((p) => [p.path, p.conversations.map((c) => c.id)])).toEqual([
      ["/r", ["w", "m"]],
    ]);
    expect(projects[0]?.conversations[0]?.description).toBe("Worktree x");
    expect(projects[0]?.conversations[1]?.description).toBeUndefined();
    expect(looseOf(sessions, new Set()).map((c) => c.id)).toEqual(["h"]);
    expect(pastIn(history, "/r").map((h) => h.id)).toEqual(["p1", "p3"]);
    expect(pastAtHome(history).map((h) => h.id)).toEqual(["p2"]);
  });

  it("say what needs the reader first", () => {
    const failed = create(TurnOutcomeSchema, { status: TurnStatus.FAILED });
    const running = session("r", "/w", 1, { state: SessionState.RUNNING });
    const waiting = waitingSessions([
      create(RequestSchema, { id: "q", sessionId: "r" }),
      create(RequestSchema, { id: "q2", sessionId: "f", answer: { optionId: "allow" } }),
    ]);
    expect(sessionStatus(running, waiting)).toBe("waiting");
    expect(sessionStatus(running, new Set())).toBe("running");
    expect(sessionStatus(session("f", "/w", 1, { lastTurn: failed }), waiting)).toBe("error");
    expect(sessionStatus(session("i", "/w", 1), waiting)).toBeUndefined();
    const tasked = session("b", "/w", 1, { background: [{ task: "t", call: "c" }] });
    expect(sessionStatus(tasked, new Set())).toBe("running");
  });

  it("are named after the first line of the first message", () => {
    expect(draftTitle("  Fix the build\nIt fails on CI")).toBe("Fix the build");
    expect(draftTitle("x".repeat(100))).toHaveLength(80);
    // Wide characters are cut to what the Node takes, never mid-character.
    const wide = draftTitle("长".repeat(100));
    expect(new TextEncoder().encode(wide).length).toBeLessThanOrEqual(200);
    expect(wide).toBe(`${"长".repeat(65)}…`);
    expect(draftTitle("😀".repeat(100))).toBe(`${"😀".repeat(49)}…`);
  });
});

describe("nestUnder", () => {
  const row = (id: string) => ({ id, title: id });
  const tree = (rows: { id: string; children?: unknown[] }[]): unknown =>
    rows.map((r) => (r.children ? { [r.id]: tree(r.children as never) } : r.id));

  it("puts each under the one it was started from, as deep as they go", () => {
    const parents: Record<string, string> = { b: "a", c: "b", d: "a" };
    const [rows] = nestUnder([["a", "b", "c", "d", "e"].map(row)], (id) => parents[id]);
    expect(tree(rows!)).toEqual([{ a: [{ b: ["c"] }, "d"] }, "e"]);
  });

  it("puts one started in another list under its starter, by when each started", () => {
    const parents: Record<string, string> = { b: "a", c: "a", d: "x" };
    const rank: Record<string, number> = { a: 0, b: 1, c: 2, d: 3, x: 4 };
    const lists = nestUnder(
      [["a", "c"].map(row), ["b", "d"].map(row), ["x"].map(row)],
      (id) => parents[id],
      (id) => rank[id]!,
    );
    expect(lists.map(tree)).toEqual([[{ a: ["b", "c"] }], [], [{ x: ["d"] }]]);
  });

  it("leaves out a project whose conversations all went under their starters elsewhere", () => {
    const parents: Record<string, string> = { worker: "lead" };
    const before = [["lead"].map(row), ["worker"].map(row), []];
    const after = nestUnder(before, (id) => parents[id]);
    expect(after.map((rows, i) => emptiedByNesting(before[i]!, rows, false))).toEqual([
      false,
      true,
      false,
    ]);
    // One the person added stays, empty.
    expect(emptiedByNesting(before[1]!, after[1]!, true)).toBe(false);
  });

  it("keeps every member of a cycle reachable exactly once, including its descendants", () => {
    const parents: Record<string, string> = { a: "b", b: "c", c: "a", d: "a" };
    const [rows] = nestUnder([["a", "b", "c", "d"].map(row)], (id) => parents[id]);
    expect(tree(rows!)).toEqual([{ a: [{ c: ["b"] }, "d"] }]);
  });

  it("summarizes a deep chain without recursive traversal", () => {
    const rows = Array.from({ length: 12000 }, (_, i) => row(String(i)));
    const [nested] = nestUnder([rows], (id) => (id === "0" ? undefined : String(Number(id) - 1)));
    const [root] = fewerChildren(nested!, "11999");
    expect(root?.summary).toMatchObject({ total: 11999, current: true });
  });

  it("keeps at the top one whose starter is elsewhere or itself", () => {
    const parents: Record<string, string> = { a: "gone", b: "b" };
    expect(tree(nestUnder([["a", "b"].map(row)], (id) => parents[id])[0]!)).toEqual(["a", "b"]);
  });
});

describe("fewerChildren", () => {
  const row = (id: string, extra: Partial<AppConversation> = {}): AppConversation => ({
    id,
    title: id,
    ...extra,
  });
  it("lets subagents that ended go, but the open one", () => {
    const children = [
      row("p/a/run", { status: "running" }),
      row("p/a/done1"),
      row("p/a/open"),
      row("p/a/done2"),
      row("child"),
    ];
    const [parent] = fewerChildren([row("p", { children })], "p/a/open");
    expect(parent?.children?.map((c) => c.id)).toEqual(["p/a/run", "p/a/open", "child"]);
  });
});

it("finds a session archived before its agent recorded it among the past", () => {
  const archived = create(SessionSchema, {
    id: "s1",
    agent: "a",
    cwd: "/w",
    title: "Early",
    unlisted: true,
  });
  const listed = create(SessionSchema, { id: "s2", agent: "a", cwd: "/w" });
  const past = withArchived([], [archived, listed]);
  expect(pastIn(past, "/w", unlistedOf([archived, listed])).map((h) => h.session)).toEqual(["s1"]);
});

it("keeps cwd-less history in a machine group without inventing a project", () => {
  const history = [
    create(PastSessionSchema, { id: "unknown", native: "external", updatedMs: 3n }),
    create(PastSessionSchema, { id: "project", cwd: "/work/project", updatedMs: 2n }),
    create(PastSessionSchema, { id: "home", home: true, updatedMs: 1n }),
    create(PastSessionSchema, { id: "listed", session: "active", updatedMs: 4n }),
  ];
  expect(pastWithoutDirectory(history).map((h) => h.id)).toEqual(["unknown"]);
  expect(pastWithoutDirectory(history)[0]?.cwd).toBe("");
  expect(pastAtHome(history).map((h) => h.id)).toEqual(["home"]);
  expect(pastIn(history, "/work/project").map((h) => h.id)).toEqual(["project"]);
  expect(pastWithoutDirectory(history, new Set(["active"])).map((h) => h.id)).toEqual([
    "listed",
    "unknown",
  ]);
});
