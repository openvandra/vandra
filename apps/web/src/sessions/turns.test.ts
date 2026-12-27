import { create, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import {
  ItemSchema,
  SessionSchema,
  SessionState,
  TurnOutcomeSchema,
  TurnSchema,
  TurnStatus,
  TurnUsageSchema,
  TurnViaSchema,
  turnId,
  UnpricedReason,
} from "@vandra/app";
import { describe, expect, it } from "vitest";
import type { Entry } from "./model.ts";
import {
  callName,
  clock,
  duration,
  elsewhereSince,
  forkPoint,
  keptByFork,
  messageRow,
  rewindPoint,
  rows,
  runningSince,
  startsTurn,
  turnRecords,
} from "./turns.ts";

const epoch = new Uint8Array([1]);
const user = (id: string, at?: number): Entry => ({
  kind: "message",
  role: "user",
  id,
  text: id,
  live: at === undefined,
  ...(at === undefined ? {} : { at }),
});
const agent = (id: string, at: number): Entry => ({
  kind: "message",
  role: "agent",
  id,
  text: id,
  live: false,
  at,
});
const idle = (status = TurnStatus.COMPLETED) =>
  create(SessionSchema, {
    state: SessionState.IDLE,
    lastTurn: create(TurnOutcomeSchema, { status }),
  });
const record = (start: number, status: TurnStatus, ms: number) =>
  create(TurnSchema, {
    start: BigInt(start),
    epoch,
    startedMs: 1000n,
    endedMs: BigInt(1000 + ms),
    outcome: create(TurnOutcomeSchema, { status }),
  });

const shape = (r: ReturnType<typeof rows>) =>
  r.map((x) =>
    x.kind === "turn" ? `${x.state}:${x.entries.map((e) => e.id)}:${x.durationMs ?? ""}` : x.kind,
  );

describe("rows", () => {
  it("keeps structured recovery details with an earlier failed turn", () => {
    const r = record(0, TurnStatus.FAILED, 10);
    r.outcome = create(TurnOutcomeSchema, {
      status: TurnStatus.FAILED,
      code: "provider_unavailable",
      providerName: "Example Relay",
      error: "synthetic",
    });
    const got = rows([user("u", 0), agent("a", 1)], idle(), [r], 0n, epoch);
    const failed = got.find((row) => row.kind === "turn");
    expect(failed?.kind === "turn" && failed.failure).toEqual(r.outcome);
  });
  it("split turns at the user's messages, each as its record says", () => {
    const entries = [user("u1", 0), agent("a1", 1), user("u2", 2), agent("a2", 3), agent("a3", 4)];
    const records = [record(0, TurnStatus.FAILED, 4000), record(2, TurnStatus.COMPLETED, 48_000)];
    expect(shape(rows(entries, idle(), records, 0n, epoch))).toEqual([
      "user",
      "error:a1:4000",
      "user",
      "done:a2,a3:48000",
    ]);
  });

  it("find records by offset in a view that starts later, under its epoch only", () => {
    const entries = [user("u1", 0), agent("a1", 1)];
    expect(shape(rows(entries, idle(), [record(10, TurnStatus.FAILED, 1)], 10n, epoch))).toEqual([
      "user",
      "error:a1:1",
    ]);
    const other = { ...record(10, TurnStatus.FAILED, 1), epoch: new Uint8Array([2]) };
    expect(shape(rows(entries, idle(), [other], 10n, epoch))).toEqual(["user", "done:a1:"]);
  });

  it("make the latest turn the session's while it runs", () => {
    const running = create(SessionSchema, { state: SessionState.RUNNING });
    const entries = [user("u1", 0), agent("a1", 1)];
    expect(shape(rows(entries, running, [record(0, TurnStatus.COMPLETED, 5)], 0n, epoch))).toEqual([
      "user",
      "running:a1:",
    ]);
  });

  it("keep the latest turn as it ended until the running one shows something", () => {
    const running = create(SessionSchema, { state: SessionState.RUNNING, turns: 2n });
    const entries = [user("u1", 0), agent("a1", 1)];
    const records = [
      { ...record(0, TurnStatus.COMPLETED, 5), id: turnId(1n) },
      create(TurnSchema, { id: turnId(2n), start: 2n, epoch, startedMs: 2000n }),
    ];
    expect(shape(rows(entries, running, records, 0n, epoch))).toEqual(["user", "done:a1:5"]);
  });

  it("begin a turn the agent began on its own where its record starts", () => {
    const entries = [user("u1", 0), agent("a1", 1), agent("n1", 2), agent("w1", 3), agent("w2", 4)];
    const woken = { ...record(3, TurnStatus.COMPLETED, 7000), woken: true };
    expect(
      shape(rows(entries, idle(), [record(0, TurnStatus.COMPLETED, 5), woken], 0n, epoch)),
    ).toEqual(["user", "done:a1,n1:5", "done:w1,w2:7000"]);
  });

  it("take turns run elsewhere, and the one after a compaction, from the Node's records", () => {
    const entries: Entry[] = [
      user("u1", 0),
      agent("a1", 1),
      { kind: "compaction", id: "c", summary: "", live: false, at: 2 },
      agent("a2", 3),
    ];
    const found = (start: number, end: number | undefined, ms: number, status?: TurnStatus) =>
      create(TurnSchema, {
        id: `x${start}`,
        external: true,
        epoch,
        start: BigInt(start),
        ...(end === undefined ? {} : { end: BigInt(end) }),
        startedMs: 1000n,
        endedMs: BigInt(1000 + ms),
        ...(status ? { outcome: create(TurnOutcomeSchema, { status }) } : {}),
      });
    expect(
      shape(
        rows(
          entries,
          idle(),
          [found(0, 2, 30, TurnStatus.CANCELLED), found(2, undefined, 40)],
          0n,
          epoch,
        ),
      ),
    ).toEqual(["user", "stopped:a1:30", "compaction", "done:a2:40"]);
    // A turn begun before the view.
    expect(
      shape(rows(entries.slice(1), idle(), [found(0, 2, 30, TurnStatus.COMPLETED)], 0n, epoch))[0],
    ).toBe("done:a1:30");
  });

  it("stop a turn the agent says was interrupted", () => {
    const entries: Entry[] = [
      user("u1", 0),
      agent("a1", 1),
      { kind: "interruption", id: "i", live: false, at: 2 },
    ];
    expect(shape(rows(entries, idle(), [], 0n, epoch))).toEqual(["user", "stopped:a1:"]);
  });

  it("say who stopped a turn: its user, unless the Node went away", () => {
    const entries: Entry[] = [
      user("u1", 0),
      agent("a1", 1),
      { kind: "interruption", id: "i", live: false, at: 2 },
    ];
    const by = (status: TurnStatus) => {
      const turn = rows(entries, idle(), [record(0, status, 2)], 0n, epoch)[1];
      return turn?.kind === "turn" && turn.state === "stopped" ? Boolean(turn.byYou) : undefined;
    };
    expect(by(TurnStatus.CANCELLED)).toBe(true);
    expect(by(TurnStatus.INTERRUPTED)).toBe(false);
  });

  it("show a turn stopped before it showed anything", () => {
    const entries: Entry[] = [
      user("u1", 0),
      { kind: "interruption", id: "i", live: false, at: 1 },
      user("u2", 2),
      agent("a2", 3),
    ];
    expect(shape(rows(entries, idle(), [], 0n, epoch))).toEqual([
      "user",
      "stopped::",
      "user",
      "done:a2:",
    ]);
  });

  it("take how the latest turn ended from the session when it has no record", () => {
    const entries = [user("u1", 0), agent("a1", 1), user("u2", 2), agent("a2", 3)];
    expect(shape(rows(entries, idle(TurnStatus.FAILED), [], 0n, epoch))).toEqual([
      "user",
      "done:a1:",
      "user",
      "error:a2:",
    ]);
  });

  it("divide turns at a compaction", () => {
    const entries: Entry[] = [
      user("u1", 0),
      agent("a1", 1),
      { kind: "compaction", id: "c", summary: "s", live: false, at: 2 },
      agent("a2", 3),
    ];
    expect(shape(rows(entries, idle(), [], 0n, epoch))).toEqual([
      "user",
      "done:a1:",
      "compaction",
      "done:a2:",
    ]);
  });
});

describe("failed turns", () => {
  const failed = (n: bigint, start: number, error: string, prompt?: string) =>
    create(TurnSchema, {
      id: turnId(n),
      start: BigInt(start),
      epoch,
      outcome: create(TurnOutcomeSchema, { status: TurnStatus.FAILED, error }),
      ...(prompt ? { prompt, unrecorded: true } : {}),
    });
  const prompt = (n: bigint, at: number): Entry => ({ ...user(`prompt:${turnId(n)}`, at) });

  it("keep where a bridged turn's requests left from when it failed before showing anything", () => {
    const via = create(TurnViaSchema, { node: "n2", agent: "claude", provider: "acct" });
    const s = create(SessionSchema, { state: SessionState.IDLE, turns: 2n });
    const records = [{ ...failed(1n, 0, "overloaded", "go"), via }, failed(2n, 1, "done")];
    const out = rows([prompt(1n, 0), user("u2", 1)], s, records, 0n, epoch);
    const row = out.find((r) => r.kind === "turn");
    expect(row?.kind === "turn" && [row.state, row.entries.length, row.via]).toEqual([
      "error",
      0,
      via,
    ]);
  });

  it("say why each failed, those before the agent showed anything too, but the latest", () => {
    const s = create(SessionSchema, {
      state: SessionState.IDLE,
      turns: 4n,
      lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.FAILED, error: "503" }),
    });
    const records = [
      failed(1n, 0, "overloaded"),
      failed(2n, 2, "503", "go"),
      failed(3n, 2, "held", "go"),
      failed(4n, 2, "held", "go"),
    ];
    const entries = [user("u1", 0), agent("a1", 1), prompt(2n, 2), prompt(3n, 2), prompt(4n, 2)];
    const out = rows(entries, s, records, 0n, epoch);
    expect(
      out.map((r) => (r.kind === "turn" ? `${r.state}:${r.entries.length}:${r.error}` : r.kind)),
    ).toEqual([
      "user",
      "error:1:overloaded",
      "user",
      "error:0:503",
      "user",
      "error:0:held",
      "user",
    ]);
  });

  it("keep saying what happened after them, but the latest", () => {
    const note = (atMs: bigint) => ({
      atMs,
      kind: { case: "wakeupsStopped" as const, value: {} },
    });
    const noted = (n: bigint, start: number, prompt?: string) =>
      create(TurnSchema, {
        id: turnId(n),
        start: BigInt(start),
        epoch,
        outcome: { status: TurnStatus.COMPLETED, note: note(n) },
        ...(prompt ? { prompt, unrecorded: true } : {}),
      });
    const records = [noted(1n, 0), noted(2n, 2, "go"), noted(3n, 2)];
    const entries = [user("u1", 0), agent("a1", 1), prompt(2n, 2), user("u3", 2), agent("a3", 3)];
    const notes = (lastTurn: MessageInitShape<typeof TurnOutcomeSchema>) =>
      rows(
        entries,
        create(SessionSchema, { state: SessionState.IDLE, turns: 3n, lastTurn }),
        records,
        0n,
        epoch,
      ).flatMap((r) => (r.kind === "turn" ? [`${r.state}:${r.error}:${r.note?.atMs}`] : []));
    const earlier = ["done:undefined:1", "done:undefined:2"];
    expect(notes({ note: note(3n) })).toEqual([...earlier, "done:undefined:undefined"]);
    // The process then failed to start, which the session says instead.
    expect(notes({ status: TurnStatus.FAILED, error: "no" })).toEqual([
      ...earlier,
      "done:undefined:3",
    ]);
  });
});

describe("rows without records", () => {
  const timed = <E extends Entry>(e: E, timeMs: number): E => ({ ...e, timeMs });
  it("time a turn from its message, or the compaction before it, to its last entry", () => {
    const entries: Entry[] = [
      timed(user("u1", 0), 1000),
      timed(agent("a1", 1), 3000),
      timed(agent("a2", 2), 9000),
      timed({ kind: "compaction", id: "c", summary: "s", live: false, at: 3 }, 10_000),
      timed(agent("a3", 4), 12_000),
      timed(user("u2", 5), 20_000),
      agent("a4", 6),
    ];
    expect(shape(rows(entries, idle(), [], 0n, epoch))).toEqual([
      "user",
      "done:a1,a2:8000",
      "compaction",
      "done:a3:2000",
      "user",
      "done:a4:",
    ]);
  });

  it("time no turn whose message has no time", () => {
    const entries = [user("u1", 0), timed(agent("a1", 1), 3000)];
    expect(shape(rows(entries, idle(), [], 0n, epoch))).toEqual(["user", "done:a1:"]);
  });
});

describe("callName", () => {
  it("names the tool, and its title unless that only repeats it", () => {
    expect(callName("mcp__x__y", "say hi")).toBe("y · x: say hi");
    expect(callName("TaskStop", "TaskStop")).toBe("TaskStop");
    expect(callName("TaskStop", "")).toBe("TaskStop");
  });
});

describe("clock", () => {
  const now = new Date(2026, 10, 8, 15, 0);
  it("says the time today, the day this year and the year before that", () => {
    const today = clock(new Date(2026, 10, 8, 9, 5).getTime(), now);
    const earlier = clock(new Date(2026, 10, 7, 21, 57).getTime(), now);
    const lastYear = clock(new Date(2025, 10, 7, 21, 57).getTime(), now);
    expect(today).not.toMatch(/Nov|2026/);
    expect(earlier).toMatch(/Nov/);
    expect(earlier).not.toMatch(/2026/);
    expect(lastYear).toMatch(/2025/);
  });
});

describe("duration", () => {
  it("words lengths of time", () => {
    expect(duration(400)).toBe("1s");
    expect(duration(48_000)).toBe("48s");
    expect(duration(125_000)).toBe("2m 5s");
    expect(duration(3_725_000)).toBe("1h 2m");
  });
});

it("locates search hits by their scroller row before their text is mounted", () => {
  const entries = [user("question", 0), agent("first", 1), agent("answer", 2)];
  const shown = rows(entries, idle(), [], 0n, epoch);
  expect(messageRow(shown, "question")).toMatchObject({ kind: "user", entry: { id: "question" } });
  expect(messageRow(shown, "answer")).toMatchObject({ kind: "turn", id: "first" });
  expect(messageRow(shown, "not-loaded")).toBeUndefined();
});

describe("startsTurn", () => {
  const item = (kind: Parameters<typeof create<typeof ItemSchema>>[1]) =>
    toBinary(ItemSchema, create(ItemSchema, kind));
  it("cuts before a user's message or a compaction only", () => {
    expect(startsTurn(item({ id: "u", kind: { case: "user", value: { text: "hi" } } }))).toBe(true);
    expect(startsTurn(item({ id: "c", kind: { case: "compaction", value: {} } }))).toBe(true);
    expect(startsTurn(item({ id: "s", kind: { case: "user", value: { steer: true } } }))).toBe(
      false,
    );
    expect(startsTurn(item({ id: "i", kind: { case: "user", value: { attachedTo: "u" } } }))).toBe(
      false,
    );
    expect(startsTurn(item({ id: "a", kind: { case: "agent", value: { text: "hi" } } }))).toBe(
      false,
    );
    expect(
      startsTurn(item({ id: "r", kind: { case: "toolResult", value: { callId: "c" } } })),
    ).toBe(false);
  });
});

describe("a turn's usage", () => {
  const used = (
    id: string,
    input: number,
    output: number,
    model = "",
    cost?: number,
    more: { estimated?: true; unpriced?: UnpricedReason } = {},
  ): Entry => ({
    kind: "usage",
    id,
    live: false,
    input,
    cacheRead: input * 10,
    cacheWrite: 1,
    output,
    model,
    ...(cost === undefined ? {} : { cost }),
    ...more,
  });
  it("sums its requests', shown with no entry of their own", () => {
    const got = rows(
      [
        user("u1", 0),
        used("r0", 5, 0, "claude-x", 0.5),
        agent("a1", 2),
        used("r1", 100, 10, "claude-y", 1),
        agent("a2", 4),
        used("r2", 200, 20, "claude-x"),
        user("u2", 6),
        agent("a3", 7),
      ],
      idle(),
      [],
      0n,
      epoch,
    );
    const turns = got.flatMap((r) => (r.kind === "turn" ? [r] : []));
    expect(turns.map((r) => [r.entries.map((e) => e.id), r.usage])).toEqual([
      [
        ["a1", "a2"],
        {
          requests: 3,
          input: 305,
          cacheRead: 3050,
          cacheWrite: 3,
          output: 30,
          models: ["claude-x", "claude-y"],
          cost: 1.5,
          estimated: 0,
          unpriced: 1,
          // A request of no reason given, as from an older Node.
          why: { endpoint: 0, cacheLifetime: 0, speed: 0, model: 0, unknown: 1 },
          snapshot: false,
        },
      ],
      [["a3"], undefined],
    ]);
  });

  it("starts with its record", () => {
    const entries = [user("u1", 0), agent("a1", 1), used("r1", 1, 1, "claude-x", 2)];
    const [, turn] = rows(entries, idle(), [record(0, TurnStatus.COMPLETED, 5)], 0n, epoch);
    expect(turn?.kind === "turn" && turn.startedMs).toEqual(1000);
  });
  it("a turn's usage is what the Node summed as it ended, whatever the view holds", () => {
    const records = [
      {
        ...record(0, TurnStatus.COMPLETED, 5),
        usage: create(TurnUsageSchema, {
          requests: 3n,
          input: 7n,
          cacheRead: 1n,
          cacheWrite: 2n,
          output: 4n,
          models: ["claude-x"],
          cost: 0.5,
          estimated: 0.25,
          unpriced: 3n,
          why: { endpoint: 1n, speed: 1n },
        }),
      },
    ];
    // The view holds one of its three requests.
    const [, turn] = rows(
      [user("u1", 0), agent("a1", 1), used("r1", 1, 1, "claude-x", 2)],
      idle(),
      records,
      0n,
      epoch,
    );
    expect(turn?.kind === "turn" && turn.usage).toEqual({
      requests: 3,
      input: 7,
      cacheRead: 1,
      cacheWrite: 2,
      output: 4,
      models: ["claude-x"],
      cost: 0.5,
      estimated: 0.25,
      unpriced: 3,
      // Those of no other reason are the model's.
      why: { endpoint: 1, cacheLifetime: 0, speed: 1, model: 1, unknown: 0 },
      snapshot: true,
    });
    // A record older than reasons gives none: unknown, not the model's.
    const old = record(0, TurnStatus.COMPLETED, 5);
    old.usage = create(TurnUsageSchema, { requests: 2n, unpriced: 2n });
    const [, before] = rows([user("u1", 0), agent("a1", 1)], idle(), [old], 0n, epoch);
    expect(before?.kind === "turn" && before.usage && before.usage.why).toEqual({
      endpoint: 0,
      cacheLifetime: 0,
      speed: 0,
      model: 0,
      unknown: 2,
    });
  });

  it("counts each request not priced by why, and the estimated part of the cost", () => {
    const [, turn] = rows(
      [
        user("u1", 0),
        agent("a1", 1),
        used("r1", 1, 1, "m", 2, { estimated: true }),
        used("r2", 1, 1, "m", 1),
        used("r3", 1, 1, "m", undefined, { unpriced: UnpricedReason.ENDPOINT }),
        used("r4", 1, 1, "m", undefined, { unpriced: UnpricedReason.ENDPOINT }),
        used("r5", 1, 1, "m", undefined, { unpriced: UnpricedReason.CACHE_LIFETIME }),
      ],
      idle(),
      [],
      0n,
      epoch,
    );
    expect(turn?.kind === "turn" && turn.usage).toMatchObject({
      cost: 3,
      estimated: 2,
      unpriced: 3,
      why: { endpoint: 2, cacheLifetime: 1, speed: 0, model: 0, unknown: 0 },
      snapshot: false,
    });
  });
});

describe("a turn a process outside the Node runs", () => {
  const elsewhere = (busy: boolean, start?: bigint) =>
    create(SessionSchema, {
      state: SessionState.IDLE,
      elsewhere: busy
        ? { busy, sinceMs: 1500n, epoch, ...(start === undefined ? {} : { start }) }
        : {},
    });
  const entries = [user("u1", 0), agent("a1", 1), agent("a2", 2)];
  it("goes on while that process is busy, timed from its start", () => {
    const shown = rows(
      entries,
      elsewhere(true),
      [record(0, TurnStatus.COMPLETED, 9000)],
      0n,
      epoch,
    );
    expect(shape(shown)).toEqual(["user", "running:a1,a2:"]);
    expect(elsewhereSince(elsewhere(true))).toBe(1500);
    // Busy again since after its last turn: that one ended.
    expect(shape(rows(entries, elsewhere(true, 3n), [], 0n, epoch))).toEqual([
      "user",
      "done:a1,a2:",
    ]);
  });
  it("is over once it is idle, and a later message is not its turn", () => {
    const records = [record(0, TurnStatus.COMPLETED, 9000)];
    expect(shape(rows(entries, elsewhere(false), records, 0n, epoch))).toEqual([
      "user",
      "done:a1,a2:9000",
    ]);
    const asked = rows([...entries, user("u2", 3)], elsewhere(true), records, 0n, epoch);
    expect(shape(asked)).toEqual(["user", "done:a1,a2:9000", "user"]);
    expect(elsewhereSince(elsewhere(false))).toBeUndefined();
  });
});

describe("runningSince", () => {
  const started = (n: bigint, ms: number, status?: TurnStatus) =>
    create(TurnSchema, {
      id: turnId(n),
      startedMs: BigInt(ms),
      ...(status === undefined ? {} : { outcome: create(TurnOutcomeSchema, { status }) }),
    });
  const running = create(SessionSchema, { state: SessionState.RUNNING, turns: 2n });
  it("is when the session's running turn started", () => {
    const records = [started(1n, 1000, TurnStatus.COMPLETED), started(2n, 5000)];
    expect(runningSince(running, records)).toBe(5000);
  });
  it("is unknown when the session is idle, or the turn is not the running one", () => {
    expect(runningSince(idle(), [started(2n, 5000)])).toBeUndefined();
    // A turn the Node stopped without seeing end has no outcome either.
    expect(runningSince(running, [started(1n, 1000)])).toBeUndefined();
    expect(runningSince(running, [started(2n, 5000, TurnStatus.FAILED)])).toBeUndefined();
  });
});

describe("Codex steers", () => {
  const session = () => create(SessionSchema, { agent: "codex", state: SessionState.IDLE });
  const turn = () =>
    create(TurnSchema, {
      id: turnId(1n),
      epoch,
      start: 10n,
      end: 14n,
      outcome: { status: TurnStatus.COMPLETED },
    });
  const entries = () => [
    user("prompt", 0),
    agent("before", 1),
    user("denial", 2),
    agent("after", 3),
  ];

  it("keeps a user item after the prompt inside the recorded turn", () => {
    const shown = rows(entries(), session(), [turn()], 10n, epoch);
    expect(shown).toHaveLength(2);
    expect(shown[1]).toMatchObject({
      kind: "turn",
      state: "done",
      entries: [{ id: "before" }, { id: "denial", steer: true }, { id: "after" }],
    });
  });

  it("keeps consecutive steers even before the agent says anything", () => {
    const shown = rows(
      [user("prompt", 0), user("one", 1), user("two", 2)],
      session(),
      [turn()],
      10n,
      epoch,
    );
    expect(shown[1]).toMatchObject({
      recordId: turnId(1n),
      entries: [
        { id: "one", steer: true },
        { id: "two", steer: true },
      ],
    });
  });

  it.each(["claude", "unknown"])("does not infer the sender of %s user items", (agent) => {
    expect(
      rows(entries(), create(SessionSchema, { agent }), [turn()], 10n, epoch).filter(
        (r) => r.kind === "user",
      ),
    ).toHaveLength(2);
  });

  it("does not use ranges from another epoch", () => {
    expect(
      rows(entries(), session(), [turn()], 10n, new Uint8Array([2])).filter(
        (r) => r.kind === "user",
      ),
    ).toHaveLength(2);
  });

  it("does not treat the end offset or a pending send as a steer", () => {
    const shown = rows(
      [...entries(), user("next", 4), user("pending")],
      session(),
      [turn()],
      10n,
      epoch,
    );
    expect(shown.filter((r) => r.kind === "user").map((r) => r.entry.id)).toEqual([
      "prompt",
      "next",
      "pending",
    ]);
  });

  it("finds a turn begun before the view by the record whose range holds it", () => {
    const shown = rows(entries().slice(1), session(), [turn()], 10n, epoch);
    expect(shown.filter((r) => r.kind === "user")).toHaveLength(0);
    expect(shown[0]).toMatchObject({
      kind: "turn",
      entries: [{ id: "before" }, { id: "denial", steer: true }, { id: "after" }],
    });
  });

  it("uses an open range only for the current running turn", () => {
    const record = turn();
    delete record.end;
    delete record.outcome;
    const running = create(SessionSchema, {
      agent: "codex",
      turns: 1n,
      state: SessionState.RUNNING,
    });
    expect(rows(entries(), running, [record], 10n, epoch)[1]).toMatchObject({
      state: "running",
      entries: [{ id: "before" }, { steer: true }, { id: "after" }],
    });
    expect(
      rows(entries(), session(), [record], 10n, epoch).filter((r) => r.kind === "user"),
    ).toHaveLength(2);
  });
});

describe("forking", () => {
  const turn = (entries: Entry[]) => ({
    kind: "turn" as const,
    id: "t",
    state: "done" as const,
    entries,
  });
  const agent = (id: string, live = false): Entry => ({
    id,
    live,
    kind: "message",
    role: "agent",
    text: id,
  });

  it("forks a turn at its agent's last message written down", () => {
    expect(
      forkPoint(
        turn([
          agent("a1"),
          { id: "r", live: false, kind: "reasoning", text: "" },
          agent("a2"),
          agent("a3", true),
        ]),
      ),
    ).toBe("a2");
    expect(
      forkPoint(turn([{ id: "r", live: false, kind: "reasoning", text: "" }])),
    ).toBeUndefined();
  });

  it("shows a copy yet to be made through the item it keeps", () => {
    const items = ["u1", "a1", "u2", "a2"].map((id) => ({ id }));
    const ids = (s: Parameters<typeof keptByFork>[1]) => keptByFork(items, s).map((i) => i.id);
    expect(ids(create(SessionSchema, { forkFrom: "o", forkAt: "a1" }))).toEqual(["u1", "a1"]);
    // Once made, the copy is the agent's own.
    expect(ids(create(SessionSchema, { native: "n", forkFrom: "o", forkAt: "a1" }))).toHaveLength(
      4,
    );
    expect(ids(create(SessionSchema, { forkFrom: "o" }))).toHaveLength(4);
    // Kept through an item before what was read, none of it is shown.
    expect(ids(create(SessionSchema, { forkFrom: "o", forkAt: "a0" }))).toEqual([]);
  });
});

describe("rewinding", () => {
  // Three turns, each a user's message and the agent's answer; the
  // second's answer is only a thought.
  const entries = [
    user("u1", 0),
    agent("a1", 1),
    user("u2", 2),
    { id: "t2", live: false, kind: "reasoning", text: "", at: 3 } as Entry,
    user("u3", 4),
    agent("a3", 5),
  ];
  const records = [0, 2, 4].map((start, i) =>
    create(TurnSchema, {
      ...record(start, TurnStatus.COMPLETED, 1),
      id: turnId(BigInt(i + 1)),
    }),
  );
  const shown = rows(entries, idle(), records, 0n, epoch);
  const at = (id: string) =>
    rewindPoint(
      shown,
      shown.findIndex((r) => r.kind === "user" && r.entry.id === id),
    );

  it("takes a message back to its agent's last word before it, with its turn", () => {
    expect(at("u2")).toEqual({ at: "a1", turn: turnId(2n) });
    // The first, back to nothing.
    expect(at("u1")).toEqual({ at: "", turn: turnId(1n) });
  });

  it("does not take back past a turn with nothing of the agent's to keep", () => {
    expect(at("u3")).toBeUndefined();
    expect(rewindPoint(shown, 1)).toBeUndefined();
  });

  it("does not mistake the loaded window for the start of the conversation", () => {
    expect(rewindPoint(shown, 0, 20n)).toBeUndefined();
    expect(rewindPoint(shown, 2, 20n)).toEqual({ at: "a1", turn: turnId(2n) });
  });

  it("keeps the discarded suffix hidden when the new native id arrives before its log", () => {
    const s = create(SessionSchema, {
      native: "new",
      forkFrom: "original",
      forkAt: "a1",
      rewinds: 1,
    });
    const old = create(TurnSchema, { id: turnId(2n), rewound: true, epoch });
    const rows = [{ data: toBinary(TurnSchema, old) }];
    const before = ["u1", "a1", "u2", "a2"].map((id) => ({ id }));
    const after = ["u1", "a1", "edited", "new-answer"].map((id) => ({ id }));
    const { isRewound } = turnRecords(rows);
    const previous = isRewound(epoch.slice());
    expect(keptByFork(before, s, previous)).toEqual(before.slice(0, 2));
    expect(keptByFork(after, s, isRewound(new Uint8Array([2])))).toEqual(after);
    const first = create(SessionSchema, { native: "new", rewinds: 1 });
    expect(keptByFork(before, first, previous)).toEqual([]);
  });

  it("leaves out the records of turns taken back", () => {
    const rewound = create(TurnSchema, { id: turnId(3n), rewound: true });
    const { records: kept } = turnRecords(
      [records[0]!, rewound].map((r) => ({ data: toBinary(TurnSchema, r) })),
    );
    expect(kept.map((r) => r.id)).toEqual([turnId(1n)]);
  });
});

it("attributes the guest's prompt and turn without attributing the next local turn", () => {
  const guest = { name: "Avery", network: new Uint8Array(32).fill(1) };
  const first = create(TurnSchema, {
    id: turnId(1n),
    start: 0n,
    end: 2n,
    epoch,
    guest,
    outcome: { status: TurnStatus.COMPLETED },
  });
  const second = create(TurnSchema, {
    id: turnId(2n),
    start: 2n,
    end: 4n,
    epoch,
    outcome: { status: TurnStatus.COMPLETED },
  });
  const shown = rows(
    [user("u1", 0), agent("a1", 1), user("u2", 2), agent("a2", 3)],
    idle(),
    [first, second],
    0n,
    epoch,
  );
  expect(shown[0]).toMatchObject({ kind: "user", entry: { guest: { name: "Avery" } } });
  expect(shown[1]).toMatchObject({ kind: "turn", guest: { name: "Avery" } });
  expect(shown[2]?.kind === "user" && shown[2].entry.guest).toBeUndefined();
  expect(shown[3]?.kind === "turn" && shown[3].guest).toBeUndefined();
});

describe("marked steers", () => {
  it("keep a steer the agent marked inside its turn, whatever the agent", () => {
    const session = create(SessionSchema, { agent: "claude", state: SessionState.IDLE });
    const turn = create(TurnSchema, {
      id: turnId(1n),
      epoch,
      start: 10n,
      end: 14n,
      outcome: { status: TurnStatus.COMPLETED },
    });
    const steer = { ...user("more", 2), steer: true } as Entry;
    const shown = rows(
      [user("prompt", 0), agent("before", 1), steer, agent("after", 3), user("next", 4)],
      session,
      [turn],
      10n,
      epoch,
    );
    expect(shown[1]).toMatchObject({
      kind: "turn",
      entries: [{ id: "before" }, { id: "more", steer: true }, { id: "after" }],
    });
    expect(shown[2]).toMatchObject({ kind: "user", entry: { id: "next" } });
  });
});

it("Node-continued attempts do not become historical failure cards", () => {
  const r = record(0, TurnStatus.FAILED, 10);
  r.outcome!.error = "synthetic transient";
  r.outcome!.continued = true;
  const got = rows([user("u", 0), agent("a", 1)], idle(), [r], 0n, epoch);
  expect(got.some((row) => row.kind === "turn" && row.error !== undefined)).toBe(false);
});
