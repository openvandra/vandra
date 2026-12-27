import { create } from "@bufbuild/protobuf";
import {
  newId,
  SessionSchema,
  SessionState,
  TurnOutcomeSchema,
  TurnSchema,
  turnId,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  fitsTitle,
  hasListedDescendants,
  requireRecovery,
  resumeCommand,
  runningSince,
} from "./session-actions.ts";

test("conversation titles respect the Node UTF-8 byte limit", () => {
  expect(fitsTitle("")).toBe(false);
  expect(fitsTitle("a".repeat(200))).toBe(true);
  expect(fitsTitle("a".repeat(201))).toBe(false);
  expect(fitsTitle("界".repeat(66))).toBe(true);
  expect(fitsTitle("界".repeat(67))).toBe(false);
});

test("recovery intents require the Node's current retry or external-process state", () => {
  const idle = create(SessionSchema, { id: "synthetic" });
  for (const action of ["retry", "cancel-retry", "take-over"] as const) {
    let refused = false;
    try {
      requireRecovery(idle, action);
    } catch {
      refused = true;
    }
    expect(refused).toBe(true);
  }
  const retry = create(SessionSchema, {
    id: "synthetic",
    retry: { atMs: 123n, attempt: 1, of: 3 },
  });
  expect(requireRecovery(retry, "retry")).toBe("synthetic");
  expect(requireRecovery(retry, "cancel-retry")).toBe("synthetic");
  expect(
    requireRecovery(
      create(SessionSchema, { id: "synthetic", elsewhere: { terminal: true } }),
      "take-over",
    ),
  ).toBe("synthetic");
});

test("terminal resume copies quote shell metacharacters without executing them", () => {
  expect(
    resumeCommand({ cwd: "/synthetic/project", native: "session-1" }, "agent resume {id}"),
  ).toBe("cd /synthetic/project && agent resume session-1");
  expect(resumeCommand({ cwd: "/synthetic/a b", native: "$(never-run)" }, "agent {id}")).toBe(
    "cd '/synthetic/a b' && agent '$(never-run)'",
  );
  expect(resumeCommand({ cwd: "/synthetic", native: "" }, "agent {id}")).toBe("");
  expect(resumeCommand({ cwd: "/synthetic", native: "session" })).toBe("");
});

test("pending elapsed time belongs to the active unfinished Turn", () => {
  const session = create(SessionSchema, { turns: 2n, state: SessionState.RUNNING });
  const old = create(TurnSchema, { id: turnId(1n), startedMs: 100n });
  const current = create(TurnSchema, { id: turnId(2n), startedMs: 200n });
  expect(runningSince(session, [old, current])).toBe(200);
  expect(runningSince(session, [old])).toBeUndefined();
  expect(runningSince({ ...session, state: SessionState.IDLE }, [current])).toBeUndefined();
  expect(
    runningSince(session, [{ ...current, outcome: create(TurnOutcomeSchema) }]),
  ).toBeUndefined();
});

test("hasListedDescendants finds listed children across archived intermediates", () => {
  const rootId = newId();
  const directId = newId();
  const midId = newId();
  const grandId = newId();
  const oldGrandId = newId();
  const uri = (id: string) =>
    `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/${id}`;
  const root = create(SessionSchema, { id: rootId });
  const direct = create(SessionSchema, { id: directId, parent: uri(rootId) });
  const archivedChild = create(SessionSchema, {
    id: midId,
    parent: uri(rootId),
    unlisted: true,
  });
  const grandChild = create(SessionSchema, { id: grandId, parent: uri(midId) });
  const archivedGrand = create(SessionSchema, {
    id: oldGrandId,
    parent: uri(midId),
    unlisted: true,
  });
  expect(hasListedDescendants([root], rootId)).toBe(false);
  expect(hasListedDescendants([root, direct], rootId)).toBe(true);
  expect(hasListedDescendants([root, archivedChild, archivedGrand], rootId)).toBe(false);
  expect(hasListedDescendants([root, archivedChild, grandChild], rootId)).toBe(true);
});
