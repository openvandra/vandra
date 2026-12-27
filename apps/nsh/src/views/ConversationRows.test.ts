import { create } from "@bufbuild/protobuf";
import {
  RequestSchema,
  SessionSchema,
  SessionState,
  SessionUsageSchema,
  TurnStatus,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  conversationGroups,
  conversationRows,
  costLabel,
  relativeActivity,
} from "./conversationRows.ts";
import { awaited, conversationStatus } from "./conversationStatus.ts";

test("activity comes from matching agent usage and attention is kept out of dated groups", () => {
  const now = new Date(2026, 0, 3, 12).getTime();
  const recent = create(SessionSchema, {
    id: "recent",
    agent: "sample",
    native: "one",
    createdMs: BigInt(now - 3 * 86400000),
  });
  const waiting = create(SessionSchema, {
    id: "waiting",
    state: SessionState.RUNNING,
    createdMs: BigInt(now - 1000),
  });
  const usage = create(SessionUsageSchema, {
    agent: "sample",
    native: "one",
    updatedMs: BigInt(now - 1000),
    models: [{ cost: 0.005 }, { cost: 0.02, unpriced: 1n }],
  });
  const rows = conversationRows([recent, waiting], [], [usage]);
  expect(rows.find((row) => row.session.id === "recent")?.active).toBe(now - 1000);
  expect(costLabel(rows.find((row) => row.session.id === "recent")!)).toBe("$0.03 + unpriced");
  expect(
    conversationGroups(rows, now).map((group) => [
      group.key,
      group.rows.map((row) => row.session.id),
    ]),
  ).toEqual([
    ["now", ["waiting"]],
    ["today", ["recent"]],
  ]);
  expect(relativeActivity(now + 1000, now)).toBe("now");
});

test("usage for another agent cannot change a session's activity or cost", () => {
  const session = create(SessionSchema, {
    id: "session",
    agent: "one",
    native: "same",
    createdMs: 100n,
  });
  const other = create(SessionUsageSchema, {
    agent: "two",
    native: "same",
    updatedMs: 500n,
    models: [{ cost: 3 }],
  });
  const row = conversationRows([session], [], [other])[0]!;
  expect(row.active).toBe(100);
  expect(costLabel(row)).toBe(null);
});

test("requests take precedence over running and failed status", () => {
  const session = create(SessionSchema, {
    id: "session",
    state: SessionState.RUNNING,
    lastTurn: { status: TurnStatus.FAILED },
  });
  const request = create(RequestSchema, { sessionId: "session" });
  expect(conversationStatus(session, awaited([request]))).toBe("waiting");
  expect(conversationStatus(session, awaited([]))).toBe("running");
  session.state = SessionState.IDLE;
  expect(conversationStatus(session, awaited([]))).toBe("error");
});
