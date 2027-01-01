import { create } from "@bufbuild/protobuf";
import { PastSessionSchema, ProjectSchema, SessionSchema, usageId } from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  allArchivedGroups,
  archivedAtHome,
  archivedInRemovedProjects,
  archiveProjectionKey,
  filterArchivedGroups,
  filterArchivedProjectGroups,
  filterPast,
  needsProjectRestore,
  pastInProject,
  withArchived,
} from "./archived-sessions.ts";

test("synthesizes archived sessions omitted from agent history without duplicating represented ones", () => {
  const inProject = create(SessionSchema, {
    id: "s-proj",
    agent: "agy-acp",
    native: "nat-1",
    cwd: "/work/app",
    title: "Archived project chat",
    branch: "main",
    createdMs: 10n,
    stoppedMs: 50n,
    unlisted: true,
  });
  const inScratch = create(SessionSchema, {
    id: "s-scratch",
    agent: "agy-acp",
    native: "nat-2",
    cwd: "/scratch/tmp",
    title: "Archived scratch chat",
    scratch: true,
    createdMs: 20n,
    activeMs: 60n,
    unlisted: true,
  });
  const alreadyInHistory = create(SessionSchema, {
    id: "s-known",
    agent: "claude",
    native: "nat-3",
    cwd: "/work/app",
    title: "Known in history",
    createdMs: 30n,
    unlisted: true,
  });
  const matchedByNativeOnly = create(SessionSchema, {
    id: "s-nat-only",
    agent: "claude",
    native: "nat-4",
    cwd: "/work/app",
    title: "Matched via native id",
    createdMs: 32n,
    unlisted: true,
  });
  const terminal = create(SessionSchema, {
    id: "s-term",
    agent: "claude",
    native: "nat-5",
    cwd: "/work/app",
    title: "Discovered terminal",
    nativeTerminal: true,
    createdMs: 35n,
    unlisted: true,
  });
  const listed = create(SessionSchema, {
    id: "s-listed",
    agent: "agy-acp",
    native: "nat-6",
    cwd: "/work/app",
    title: "Active chat",
    createdMs: 70n,
    unlisted: false,
  });
  const existing = [
    create(PastSessionSchema, {
      id: "claude:nat-3",
      agent: "claude",
      native: "nat-3",
      cwd: "/work/app",
      title: "Known in history",
      updatedMs: 40n,
      session: "s-known",
    }),
    create(PastSessionSchema, {
      id: "claude:nat-4",
      agent: "claude",
      native: "nat-4",
      cwd: "/work/app",
      title: "Matched via native id",
      updatedMs: 42n,
    }),
  ];

  const sessions = [inProject, inScratch, alreadyInHistory, matchedByNativeOnly, terminal, listed];
  const merged = withArchived(existing, sessions);

  const projectEntries = pastInProject(existing, sessions, "/work/app");
  expect(projectEntries.map((entry) => entry.id)).toEqual([
    usageId("agy-acp", "nat-1"),
    "claude:nat-4",
    "claude:nat-3",
  ]);
  expect([
    projectEntries[0]!.session,
    projectEntries[0]!.native,
    projectEntries[0]!.branch,
    projectEntries[0]!.updatedMs,
    projectEntries[0]!.home,
  ]).toEqual(["s-proj", "", "main", 50n, false]);
  // Native history entries without a session id gain the matching archived
  // session id so Unarchive and direct open work while preserving native Fork.
  expect([projectEntries[1]!.session, projectEntries[1]!.native]).toEqual(["s-nat-only", "nat-4"]);

  const homeEntries = archivedAtHome(existing, sessions);
  expect(homeEntries.map((entry) => entry.session)).toEqual(["s-scratch"]);
  expect([
    homeEntries[0]!.id,
    homeEntries[0]!.native,
    homeEntries[0]!.home,
    homeEntries[0]!.updatedMs,
  ]).toEqual([usageId("agy-acp", "nat-2"), "", true, 60n]);
  expect(merged.some((entry) => entry.session === "s-term")).toBe(false);
  expect(merged.some((entry) => entry.session === "s-listed")).toBe(false);
});

test("falls back to session id when native usage id collides with existing history", () => {
  const colliding = create(SessionSchema, {
    id: "s-dup",
    agent: "codex",
    native: "same-native",
    cwd: "/work/app",
    title: "Second wrapper",
    createdMs: 100n,
    unlisted: true,
  });
  const existing = [
    create(PastSessionSchema, {
      id: usageId("codex", "same-native"),
      agent: "codex",
      cwd: "/work/app",
      title: "Existing id without native field",
      updatedMs: 90n,
    }),
  ];
  const merged = withArchived(existing, [colliding]);
  expect(merged.map((entry) => entry.id)).toEqual([
    usageId("codex", "same-native"),
    "session:s-dup",
  ]);
});

test("omits native history entries linked to still-listed sessions", () => {
  const active = create(SessionSchema, {
    id: "s-active",
    agent: "claude",
    cwd: "/work/app",
    unlisted: false,
  });
  const history = [
    create(PastSessionSchema, {
      id: "claude:1",
      agent: "claude",
      native: "1",
      cwd: "/work/app",
      session: "s-active",
      updatedMs: 10n,
    }),
    create(PastSessionSchema, {
      id: "claude:2",
      agent: "claude",
      native: "2",
      cwd: "/synthetic/home",
      home: true,
      session: "s-active",
      updatedMs: 20n,
    }),
  ];
  expect(pastInProject(history, [active], "/work/app")).toEqual([]);
  expect(archivedAtHome(history, [active])).toEqual([]);
});

test("groups archived sessions whose project was removed or never listed", () => {
  const projects = [
    create(ProjectSchema, { path: "/work/kept", hidden: false }),
    create(ProjectSchema, { path: "/work/removed-proj", hidden: true }),
  ];
  const sessions = [
    create(SessionSchema, {
      id: "s-kept",
      agent: "agy-acp",
      cwd: "/work/kept",
      title: "Still in listed project",
      stoppedMs: 500n,
      unlisted: true,
    }),
    create(SessionSchema, {
      id: "s-removed-old",
      agent: "agy-acp",
      cwd: "/work/removed-proj",
      title: "Older archived chat",
      stoppedMs: 100n,
      unlisted: true,
    }),
    create(SessionSchema, {
      id: "s-removed-new",
      agent: "agy-acp",
      cwd: "/work/removed-proj/wt-feat",
      checkout: "/work/removed-proj",
      branch: "feat/x",
      title: "Worktree archived chat",
      stoppedMs: 300n,
      unlisted: true,
    }),
    create(SessionSchema, {
      id: "s-deleted-dir",
      agent: "claude",
      cwd: "/work/gone-folder",
      title: "Deleted folder chat",
      stoppedMs: 200n,
      removed: true,
      unlisted: true,
    }),
    create(SessionSchema, {
      id: "s-scratch",
      agent: "agy-acp",
      cwd: "/scratch/1",
      scratch: true,
      title: "Scratch chat",
      stoppedMs: 400n,
      unlisted: true,
    }),
    create(SessionSchema, {
      id: "s-active-in-removed",
      agent: "agy-acp",
      cwd: "/work/removed-proj",
      title: "Unarchived hidden chat",
      stoppedMs: 600n,
      unlisted: false,
    }),
  ];

  const groups = archivedInRemovedProjects([], sessions, projects);
  expect(groups.map((g) => ({ path: g.path, name: g.name, removed: g.removed }))).toEqual([
    { path: "/work/removed-proj", name: "removed-proj", removed: false },
    { path: "/work/gone-folder", name: "gone-folder", removed: true },
  ]);
  expect(groups[0]!.entries.map((e) => e.session)).toEqual(["s-removed-new", "s-removed-old"]);
  expect(groups[1]!.entries.map((e) => e.session)).toEqual(["s-deleted-dir"]);
});

test("filters past entries and removed-project groups by title, branch, project name, or path", () => {
  const projects = [create(ProjectSchema, { path: "/work/alpha-repo", hidden: true })];
  const sessions = [
    create(SessionSchema, {
      id: "s1",
      agent: "agy-acp",
      cwd: "/work/alpha-repo",
      branch: "fix/login",
      title: "Fix auth",
      stoppedMs: 200n,
      unlisted: true,
    }),
    create(SessionSchema, {
      id: "s2",
      agent: "agy-acp",
      cwd: "/work/alpha-repo",
      title: "Other topic",
      stoppedMs: 100n,
      unlisted: true,
    }),
  ];
  const groups = archivedInRemovedProjects([], sessions, projects);

  expect(filterPast(groups[0]!.entries, "login", "Untitled").map((e) => e.session)).toEqual(["s1"]);
  expect(
    filterArchivedProjectGroups(groups, "alpha", "Untitled")[0]!.entries.map((e) => e.session),
  ).toEqual(["s1", "s2"]);
  expect(
    filterArchivedProjectGroups(groups, "auth", "Untitled")[0]!.entries.map((e) => e.session),
  ).toEqual(["s1"]);
  expect(filterArchivedProjectGroups(groups, "nomatch", "Untitled")).toEqual([]);
});

test("builds centralized archive groups across active, removed, and no-project conversations with sort order", () => {
  const projects = [
    create(ProjectSchema, { path: "/work/active", hidden: false }),
    create(ProjectSchema, { path: "/work/removed", hidden: true }),
  ];
  const sessions = [
    create(SessionSchema, {
      id: "s-active-proj",
      agent: "agy-acp",
      cwd: "/work/active",
      title: "Active project archived",
      stoppedMs: 100n,
      unlisted: true,
    }),
    create(SessionSchema, {
      id: "s-removed-proj",
      agent: "agy-acp",
      cwd: "/work/removed",
      title: "Removed project archived",
      stoppedMs: 300n,
      unlisted: true,
    }),
    create(SessionSchema, {
      id: "s-home",
      agent: "claude",
      cwd: "/scratch/1",
      scratch: true,
      title: "No project archived",
      stoppedMs: 200n,
      unlisted: true,
    }),
  ];

  const newest = allArchivedGroups([], sessions, projects, {
    noProjectLabel: "Without a project",
    sort: "newest",
  });
  expect(newest.map((g) => [g.name, g.projectState, g.entries[0]!.session])).toEqual([
    ["removed", "removed", "s-removed-proj"],
    ["Without a project", "none", "s-home"],
    ["active", "listed", "s-active-proj"],
  ]);

  const oldest = allArchivedGroups([], sessions, projects, {
    noProjectLabel: "Without a project",
    sort: "oldest",
  });
  expect(oldest.map((g) => g.name)).toEqual(["active", "Without a project", "removed"]);

  expect(filterArchivedGroups(newest, "Without a project", "Untitled").map((g) => g.kind)).toEqual([
    "no-project",
  ]);
  expect(filterArchivedGroups(newest, "Removed project", "Untitled").map((g) => g.name)).toEqual([
    "removed",
  ]);

  expect(needsProjectRestore(newest[0]!.entries[0]!, projects)).toBe("/work/removed");
  expect(needsProjectRestore(newest[1]!.entries[0]!, projects)).toBe(undefined);
  expect(needsProjectRestore(newest[2]!.entries[0]!, projects)).toBe(undefined);
});

test("keeps archived sessions visible when history is gone, linked to a listed wrapper, or shared across duplicate wrappers", () => {
  const archivedWithGoneHistory = create(SessionSchema, {
    id: "s-gone-match",
    agent: "claude",
    native: "nat-gone",
    cwd: "/work/app",
    title: "Archived despite gone history",
    stoppedMs: 300n,
    unlisted: true,
  });
  const listedWrapper = create(SessionSchema, {
    id: "s-listed-wrap",
    agent: "claude",
    native: "nat-shared",
    cwd: "/work/app",
    title: "Active wrapper",
    stoppedMs: 250n,
    unlisted: false,
  });
  const archivedWrapper1 = create(SessionSchema, {
    id: "s-arch-1",
    agent: "claude",
    native: "nat-shared",
    cwd: "/work/app",
    title: "First archived wrapper",
    stoppedMs: 200n,
    unlisted: true,
  });
  const archivedWrapper2 = create(SessionSchema, {
    id: "s-arch-2",
    agent: "claude",
    native: "nat-shared",
    cwd: "/work/app",
    title: "Second archived wrapper",
    stoppedMs: 150n,
    unlisted: true,
  });
  const history = [
    create(PastSessionSchema, {
      id: "claude:nat-gone",
      agent: "claude",
      native: "nat-gone",
      cwd: "/work/app",
      gone: true,
      updatedMs: 100n,
    }),
    create(PastSessionSchema, {
      id: "claude:nat-shared",
      agent: "claude",
      native: "nat-shared",
      cwd: "/work/app",
      session: "s-listed-wrap",
      updatedMs: 240n,
    }),
  ];

  const visible = pastInProject(
    history,
    [archivedWithGoneHistory, listedWrapper, archivedWrapper1, archivedWrapper2],
    "/work/app",
  );
  expect(visible.map((entry) => entry.session)).toEqual(["s-gone-match", "s-arch-1", "s-arch-2"]);
  // A gone history entry must not steal the archived session's native usageId.
  expect(visible[0]!.id).toBe(usageId("claude", "nat-gone"));
  expect(new Set(visible.map((entry) => entry.id)).size).toBe(3);
});

test("restores hidden parent project for a deleted worktree session but skips deleted standalone projects", () => {
  const projects = [create(ProjectSchema, { path: "/work/parent", hidden: true })];
  const deletedWorktree = create(PastSessionSchema, {
    id: "session:s-wt",
    cwd: "/work/parent-wt",
    checkout: "/work/parent",
    removed: true,
    session: "s-wt",
  });
  const deletedStandalone = create(PastSessionSchema, {
    id: "session:s-dir",
    cwd: "/work/parent",
    removed: true,
    session: "s-dir",
  });
  expect(needsProjectRestore(deletedWorktree, projects)).toBe("/work/parent");
  expect(needsProjectRestore(deletedStandalone, projects)).toBe(undefined);
});

test("Archive page excludes unlinked non-archived native history and drops entries once unarchived", () => {
  const projects = [create(ProjectSchema, { path: "/work/app", hidden: false })];
  const history = [
    create(PastSessionSchema, {
      id: "claude:nat-external",
      agent: "claude",
      native: "nat-external",
      cwd: "/work/app",
      title: "External terminal session never archived in Vandra",
      updatedMs: 200n,
    }),
    create(PastSessionSchema, {
      id: "claude:nat-archived",
      agent: "claude",
      native: "nat-archived",
      cwd: "/work/app",
      title: "Archived Vandra session with native history",
      updatedMs: 150n,
    }),
  ];
  const archived = create(SessionSchema, {
    id: "s-archived",
    agent: "claude",
    native: "nat-archived",
    cwd: "/work/app",
    title: "Archived Vandra session with native history",
    stoppedMs: 160n,
    unlisted: true,
  });

  const before = allArchivedGroups(history, [archived], projects, {
    noProjectLabel: "Without a project",
  });
  expect(before.map((g) => g.entries.map((e) => [e.session, e.native]))).toEqual([
    [["s-archived", "nat-archived"]],
  ]);

  const unarchived = create(SessionSchema, { ...archived, unlisted: false });
  const after = allArchivedGroups(history, [unarchived], projects, {
    noProjectLabel: "Without a project",
  });
  expect(after).toEqual([]);
});

test("carries scratch/home classification onto matched unlinked native history entries", () => {
  const scratchSession = create(SessionSchema, {
    id: "s-scratch",
    agent: "claude",
    native: "nat-scratch",
    cwd: "/scratch/tmp-1",
    scratch: true,
    title: "Scratch chat",
    stoppedMs: 300n,
    unlisted: true,
  });
  const nativeHistory = [
    create(PastSessionSchema, {
      id: "claude:nat-scratch",
      agent: "claude",
      native: "nat-scratch",
      cwd: "/scratch/tmp-1",
      home: false,
      title: "Scratch chat",
      updatedMs: 250n,
    }),
  ];

  const home = archivedAtHome(nativeHistory, [scratchSession]);
  expect(home.map((e) => [e.session, e.native, e.home, e.updatedMs])).toEqual([
    ["s-scratch", "nat-scratch", true, 300n],
  ]);
  expect(pastInProject(nativeHistory, [scratchSession], "/scratch/tmp-1")).toEqual([]);
});

test("archiveProjectionKey stays stable across active-turn updates on unrelated listed sessions", () => {
  const history = [
    create(PastSessionSchema, {
      id: "claude:1",
      agent: "claude",
      native: "1",
      cwd: "/work/app",
      updatedMs: 10n,
    }),
  ];
  const archived = create(SessionSchema, {
    id: "s-arch",
    agent: "agy-acp",
    cwd: "/work/app",
    title: "Archived",
    stoppedMs: 50n,
    unlisted: true,
  });
  const streaming1 = create(SessionSchema, {
    id: "s-live",
    agent: "agy-acp",
    cwd: "/work/app",
    title: "Live",
    activeMs: 100n,
    unlisted: false,
  });
  const streaming2 = create(SessionSchema, {
    ...streaming1,
    activeMs: 200n,
  });

  expect(archiveProjectionKey(history, [archived, streaming1])).toBe(
    archiveProjectionKey(history, [archived, streaming2]),
  );
  const restored = create(SessionSchema, { ...archived, unlisted: false });
  expect(
    archiveProjectionKey(history, [archived, streaming1]) ===
      archiveProjectionKey(history, [restored, streaming1]),
  ).toBe(false);
});

test("carries scratch/home classification onto already-linked history entries", () => {
  const scratchSession = create(SessionSchema, {
    id: "s-linked-scratch",
    agent: "claude",
    native: "nat-linked",
    cwd: "/scratch/tmp-2",
    scratch: true,
    title: "Linked scratch chat",
    stoppedMs: 320n,
    unlisted: true,
  });
  const linkedHistory = [
    create(PastSessionSchema, {
      id: "claude:nat-linked",
      agent: "claude",
      native: "nat-linked",
      session: "s-linked-scratch",
      cwd: "/scratch/tmp-2",
      home: false,
      title: "Linked scratch chat",
      updatedMs: 250n,
    }),
  ];

  const home = archivedAtHome(linkedHistory, [scratchSession]);
  expect(home.map((e) => [e.session, e.home, e.updatedMs])).toEqual([
    ["s-linked-scratch", true, 320n],
  ]);
  expect(pastInProject(linkedHistory, [scratchSession], "/scratch/tmp-2")).toEqual([]);
});

test("keeps Open project available when a hidden project only contains deleted worktree sessions", () => {
  const projects = [create(ProjectSchema, { path: "/work/parent-repo", hidden: true })];
  const deletedWorktreeSession = create(SessionSchema, {
    id: "s-wt-only",
    agent: "agy-acp",
    cwd: "/work/parent-repo-wt",
    checkout: "/work/parent-repo",
    branch: "feat/old",
    title: "Old worktree chat",
    stoppedMs: 400n,
    removed: true,
    unlisted: true,
  });

  const removedGroups = archivedInRemovedProjects([], [deletedWorktreeSession], projects);
  expect(removedGroups.map((g) => [g.path, g.removed])).toEqual([["/work/parent-repo", false]]);

  const allGroups = allArchivedGroups([], [deletedWorktreeSession], projects, {
    noProjectLabel: "Without a project",
  });
  expect(allGroups.map((g) => [g.path, g.projectState, g.removed])).toEqual([
    ["/work/parent-repo", "removed", false],
  ]);

  // Once a standalone entry shows the parent project directory itself is gone,
  // mark the group removed even when deleted worktrees are also present.
  const deletedParentSession = create(SessionSchema, {
    id: "s-parent-gone",
    agent: "agy-acp",
    cwd: "/work/parent-repo",
    title: "Parent dir gone",
    stoppedMs: 350n,
    removed: true,
    unlisted: true,
  });
  const combined = archivedInRemovedProjects(
    [],
    [deletedWorktreeSession, deletedParentSession],
    projects,
  );
  expect(combined.map((g) => [g.path, g.removed])).toEqual([["/work/parent-repo", true]]);
});

test("excludes nativeTerminal sessions from Archive even when native history links to them", () => {
  const projects = [create(ProjectSchema, { path: "/work/app", hidden: false })];
  const terminal = create(SessionSchema, {
    id: "s-term-linked",
    agent: "claude",
    native: "nat-term",
    cwd: "/work/app",
    title: "Discovered terminal",
    nativeTerminal: true,
    unlisted: true,
  });
  const history = [
    create(PastSessionSchema, {
      id: "claude:nat-term",
      agent: "claude",
      native: "nat-term",
      session: "s-term-linked",
      cwd: "/work/app",
      title: "Discovered terminal",
      updatedMs: 100n,
    }),
  ];
  expect(
    allArchivedGroups(history, [terminal], projects, { noProjectLabel: "Without a project" }),
  ).toEqual([]);
  expect(pastInProject(history, [terminal], "/work/app")).toEqual([]);
});

test("preserves native fork metadata on Home removed-project groups and restores unlisted projects", () => {
  const projects = [create(ProjectSchema, { path: "/work/kept", hidden: false })];
  const archived = create(SessionSchema, {
    id: "s-unlisted",
    agent: "claude",
    native: "nat-u",
    cwd: "/work/never-added",
    title: "Unlisted project chat",
    stoppedMs: 500n,
    unlisted: true,
  });
  const history = [
    create(PastSessionSchema, {
      id: "claude:nat-u",
      agent: "claude",
      native: "nat-u",
      cwd: "/work/never-added",
      title: "Unlisted project chat",
      updatedMs: 490n,
    }),
  ];

  const groups = archivedInRemovedProjects(history, [archived], projects);
  expect(groups).toHaveLength(1);
  expect([groups[0]!.entries[0]!.session, groups[0]!.entries[0]!.native]).toEqual([
    "s-unlisted",
    "nat-u",
  ]);
  expect(needsProjectRestore(groups[0]!.entries[0]!, projects)).toBe("/work/never-added");
});
