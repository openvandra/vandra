import { create } from "@bufbuild/protobuf";
import { ItemSchema, PlanStatus, RequestSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { needsPendingTurn, projectRows } from "./rowProjection.ts";

test("plan updates display the latest state once per turn", () => {
  const first = create(ItemSchema, {
    id: "first",
    kind: {
      case: "plan",
      value: {
        whole: true,
        steps: [{ id: "step", text: "Read", status: PlanStatus.PENDING }],
      },
    },
  });
  const update = create(ItemSchema, {
    id: "update",
    kind: {
      case: "plan",
      value: {
        steps: [{ id: "step", status: PlanStatus.COMPLETED }],
      },
    },
  });
  const row = projectRows([first, update], [], new Map())[0];
  expect([...row.projectedPlans.keys()]).toEqual(["update"]);
  expect(row.projectedPlans.get("update")?.[0].status).toBe("done");
});

test("turn timing follows the preceding user message and stops at compaction", () => {
  const user = create(ItemSchema, {
    id: "user",
    atMs: 1000n,
    kind: { case: "user", value: { text: "Hi" } },
  });
  const answer = create(ItemSchema, {
    id: "answer",
    atMs: 4000n,
    kind: { case: "agent", value: { text: "Hello" } },
  });
  const compact = create(ItemSchema, { id: "compact", kind: { case: "compaction", value: {} } });
  const later = create(ItemSchema, {
    id: "later",
    kind: { case: "agent", value: { text: "Later" } },
  });
  const rows = projectRows([user, answer, compact, later], [], new Map());
  expect(rows[1].startedAt).toBe(1000);
  expect(rows[3].startedAt).toBeUndefined();
});

test("prepending preserves unaffected rows while joining results across pages", () => {
  const user = create(ItemSchema, {
    id: "user",
    kind: { case: "user", value: { text: "Sample" } },
  });
  const call = create(ItemSchema, {
    id: "call",
    kind: { case: "toolCall", value: { callId: "one" } },
  });
  const result = create(ItemSchema, {
    id: "result",
    kind: { case: "toolResult", value: { callId: "one", output: "ok" } },
  });
  const initial = projectRows([user, call], [], new Map());
  const older = create(ItemSchema, {
    id: "older",
    kind: { case: "user", value: { text: "Earlier" } },
  });
  const prepended = projectRows(
    [older, user, call],
    [],
    new Map(initial.map((row) => [row.row.id, row])),
  );
  expect(prepended[1]).toBe(initial[0]);
  expect(prepended[2]).toBe(initial[1]);
  const updated = projectRows(
    [older, user, call, result],
    [],
    new Map(prepended.map((row) => [row.row.id, row])),
  );
  expect(updated[1]).toBe(initial[0]);
  expect(updated[2].index.results.get("one")?.output).toBe("ok");
});

test("a call loaded before an orphaned result is matched", () => {
  const result = create(ItemSchema, {
    id: "result",
    kind: { case: "toolResult", value: { callId: "one", output: "ok" } },
  });
  const initial = projectRows([result], [], new Map());
  const call = create(ItemSchema, {
    id: "call",
    kind: { case: "toolCall", value: { callId: "one" } },
  });
  const updated = projectRows([call, result], [], new Map(initial.map((row) => [row.row.id, row])));
  expect(updated[0].index.calls.has("one")).toBe(true);
  expect(updated[0].index.results.get("one")?.output).toBe("ok");
});

test("pending turn only precedes an agent turn without an unanswered request", () => {
  const user = create(ItemSchema, { id: "user", kind: { case: "user", value: { text: "Hello" } } });
  const agent = create(ItemSchema, { id: "agent", kind: { case: "agent", value: { text: "Hi" } } });
  const userRow = projectRows([user], [], new Map())[0].row;
  const agentRow = projectRows([user, agent], [], new Map())[1].row;
  expect(needsPendingTurn(true, undefined, [])).toBe(true);
  expect(needsPendingTurn(true, userRow, [])).toBe(true);
  expect(needsPendingTurn(false, userRow, [])).toBe(false);
  expect(needsPendingTurn(true, agentRow, [])).toBe(false);
  expect(needsPendingTurn(true, userRow, [create(RequestSchema)])).toBe(false);
});
