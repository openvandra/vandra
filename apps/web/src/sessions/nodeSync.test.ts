import { AGENTS, AUDIT, HISTORY, PROJECTS, PROVIDERS, REQUESTS, SESSIONS } from "@vandra/app";
import { expect, it } from "vitest";
import { nodeSync } from "./nodeSync.ts";

const collections = [PROJECTS, SESSIONS, HISTORY, REQUESTS, AGENTS, PROVIDERS];

it("does not treat connected or partially synced catalogs as a ready workspace", () => {
  expect(nodeSync([])).toEqual({ synced: false, composerSynced: false });
  const mirrors = collections.map((collection) => ({ collection, synced: false }));
  for (const mirror of mirrors.slice(0, -1)) mirror.synced = true;
  expect(nodeSync(mirrors)).toMatchObject({ synced: false, composerSynced: false });
  mirrors.at(-1)!.synced = true;
  expect(nodeSync(mirrors)).toMatchObject({ synced: true, composerSynced: true });
});

it("waits for projects and history even when the composer is ready, but not unrelated audit data", () => {
  const mirrors = collections.map((collection) => ({ collection, synced: true }));
  const projects = mirrors.find((m) => m.collection === PROJECTS)!;
  const history = mirrors.find((m) => m.collection === HISTORY)!;
  projects.synced = false;
  history.synced = false;
  expect(nodeSync(mirrors)).toMatchObject({ synced: false, composerSynced: true });
  projects.synced = true;
  expect(nodeSync(mirrors).synced).toBe(false);
  history.synced = true;
  expect(nodeSync([...mirrors, { collection: AUDIT, synced: false }]).synced).toBe(true);
});

it("waits for saved conversation choices before the composer becomes ready", () => {
  const mirrors = collections.map((collection) => ({ collection, synced: true }));
  const sessions = mirrors.find((m) => m.collection === SESSIONS)!;
  sessions.synced = false;
  expect(nodeSync(mirrors).composerSynced).toBe(false);
  sessions.synced = true;
  expect(nodeSync(mirrors).composerSynced).toBe(true);
});
