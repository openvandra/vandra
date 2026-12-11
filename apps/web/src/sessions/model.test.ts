import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AttachmentSchema,
  type Item,
  ItemSchema,
  PlanStatus,
  SessionSchema,
  SessionState,
  TurnSchema,
  TurnStatus,
  turnId,
} from "@vandra/app";
import { expect, test } from "vitest";
import {
  attached,
  canCancel,
  canSend,
  compacting,
  composerStatus,
  conversation,
  defaultAgent,
  maxQueued,
  runningTurnStart,
  turnNotice,
  turnPrompts,
  withoutMention,
} from "./model.ts";
import { rows } from "./turns.ts";

const user = (id: string, text: string): Item =>
  create(ItemSchema, { id, kind: { case: "user", value: { text } } });
const agent = (id: string, text: string): Item =>
  create(ItemSchema, { id, kind: { case: "agent", value: { text } } });

test("conversation prefers the transcript and appends what is still live", () => {
  const got = conversation(
    [user("u1", "hi"), agent("a1", "draft"), agent("a1", "final")],
    [agent("a1", "stale live copy"), agent("p2", "typing")],
    "",
  );
  expect(got.map((e) => (e.kind === "message" ? `${e.role}:${e.text}:${e.live}` : e.kind))).toEqual(
    ["user:hi:false", "agent:final:false", "agent:typing:true"],
  );
});

const call = (id: string, callId: string): Item =>
  create(ItemSchema, {
    id,
    kind: { case: "toolCall", value: { callId, tool: "Bash", title: "ls" } },
  });
const result = (id: string, callId: string, output: string): Item =>
  create(ItemSchema, { id, kind: { case: "toolResult", value: { callId, output } } });

test("a tool's result joins its call, each shown once", () => {
  const got = conversation(
    [call("c1", "t1"), result("r1", "t1", "from transcript"), call("c2", "t2")],
    [
      call("live-c1", "t1"),
      result("live-r1", "t1", "live copy"),
      result("r2", "t2", "live result"),
      call("c3", "t3"),
    ],
    "",
  );
  expect(
    got.map((e) =>
      e.kind === "tool" ? `${e.id}:${e.result?.output ?? "running"}:${e.live}` : e.kind,
    ),
  ).toEqual(["c1:from transcript:false", "c2:live result:false", "c3:running:true"]);
});

test("entries keep when the agent recorded them, a tool's from its result", () => {
  const at = (it: Item, ms: number) => ({ ...it, atMs: BigInt(ms) });
  const got = conversation(
    [at(user("u1", "hi"), 1000), at(call("c1", "t1"), 2000), at(result("r1", "t1", "ok"), 5000)],
    [call("c2", "t2")],
    "",
  );
  expect(got.map((e) => `${e.id}:${e.timeMs ?? ""}`)).toEqual(["u1:1000", "c1:5000", "c2:"]);
  expect(got[1]).toMatchObject({ durationMs: 3000 });
  expect(got[2]).not.toHaveProperty("durationMs");
});

test("a prompt not yet delivered shows last", () => {
  const got = conversation([user("u1", "hi")], [], "next");
  expect(got.at(-1)).toEqual({
    kind: "message",
    id: "pending",
    role: "user",
    text: "next",
    live: true,
  });
});

const epoch = new Uint8Array([1]);
const running = create(SessionSchema, { state: SessionState.RUNNING, turns: 2n });
const promptTurn = (values: Parameters<typeof create<typeof TurnSchema>>[1] = {}) =>
  create(TurnSchema, {
    id: turnId(2n),
    epoch,
    start: 11n,
    startedMs: 1n,
    prompt: "look",
    unrecorded: true,
    ...values,
  });

test("a running turn's prompt precedes its transcript, live items and pending message", () => {
  const records = [
    promptTurn({
      attachments: [{ name: "notes.txt", blob: "b", mediaType: "text/plain", size: 3n }],
    }),
  ];
  const transcript = [user("u1", "earlier"), agent("a2", "working")];
  const live = [agent("a3", "typing")];
  const prompts = turnPrompts(running, records, live, 10n, epoch);
  expect(prompts).toEqual([
    {
      kind: "message",
      id: `prompt:${turnId(2n)}`,
      role: "user",
      text: "look",
      files: ["notes.txt"],
      live: true,
      at: 1,
    },
  ]);
  const got = conversation(transcript, live, "next", 1, ["next.txt"], prompts);
  expect(got.map((e) => e.id)).toEqual(["u1", `prompt:${turnId(2n)}`, "a2", "a3", "pending"]);
  expect(got.at(-1)).toMatchObject({ text: "next", files: ["next.txt"] });
  expect(rows(got.slice(0, -1), running, records, 10n, epoch).at(-1)).toMatchObject({
    state: "running",
  });
});

test("a running prompt appears before live items when the transcript ends at its start", () => {
  const transcript = [agent("a1", "earlier")];
  const live = [agent("a2", "typing")];
  const records = [promptTurn()];
  const prompts = turnPrompts(running, records, live, 10n, epoch);
  const got = conversation(transcript, live, "", 1, [], prompts);
  expect(got.map((e) => e.id)).toEqual(["a1", `prompt:${turnId(2n)}`, "a2"]);
  expect(rows(got, running, records, 10n, epoch).at(-1)).toMatchObject({ state: "running" });
});

test("a recorded or streaming user item replaces the turn prompt", () => {
  const records = [promptTurn()];
  expect(
    turnPrompts(running, [promptTurn({ unrecorded: false })], [], 10n, epoch, [
      agent("a1", "earlier"),
      user("u2", "look"),
    ]),
  ).toEqual([]);
  expect(turnPrompts(running, records, [user("u2", "look")], 10n, epoch)).toEqual([]);
});

test("a failed turn's prompt appears at its start and gives its row the recorded outcome", () => {
  const idle = create(SessionSchema, { state: SessionState.IDLE });
  const records = [
    promptTurn({
      end: 12n,
      outcome: { status: TurnStatus.FAILED, error: "failed" },
      startedMs: 1000n,
      endedMs: 3000n,
    }),
  ];
  const transcript = [agent("a1", "earlier"), agent("a2", "working"), user("u3", "later")];
  const prompts = turnPrompts(idle, records, [], 10n, epoch);
  expect(prompts[0]).toMatchObject({ at: 1, live: false, text: "look" });
  expect(prompts[0]).not.toHaveProperty("files");
  const got = conversation(transcript, [], "", undefined, [], prompts);
  expect(got.map((e) => e.id)).toEqual(["a1", `prompt:${turnId(2n)}`, "a2", "u3"]);
  expect(rows(got, idle, records, 10n, epoch)[2]).toMatchObject({
    state: "error",
    durationMs: 2000,
  });
  expect(
    turnPrompts(idle, [{ ...records[0]!, unrecorded: false }], [], 10n, epoch, [
      agent("a1", "earlier"),
      user("u2", "look"),
    ]),
  ).toEqual([]);
});

test("only turns of the same epoch that ran or run show their prompts", () => {
  const first = promptTurn({ outcome: { status: TurnStatus.FAILED } });
  // Left with no outcome by a Node that stopped: it runs no more.
  const left = promptTurn({ id: turnId(1n), start: 10n, prompt: "earlier" });
  const other = promptTurn({ epoch: new Uint8Array([9]), start: 11n });
  expect(turnPrompts(running, [left, other, first], [], 10n, epoch).map((e) => e.id)).toEqual([
    `prompt:${turnId(2n)}`,
  ]);
});

test("a failed turn with no transcript entries still shows its prompt or files alone", () => {
  const turn = create(TurnSchema, {
    id: turnId(1n),
    epoch,
    startedMs: 1n,
    prompt: "look",
    unrecorded: true,
    end: 0n,
    outcome: { status: TurnStatus.FAILED },
  });
  const idle = create(SessionSchema, { state: SessionState.IDLE });
  const prompts = turnPrompts(idle, [turn], [], 0n, epoch);
  expect(conversation([], [], "", undefined, [], prompts)).toEqual(prompts);
  const files = promptTurn({
    ...turn,
    prompt: "",
    attachments: [
      create(AttachmentSchema, { name: "notes.txt" }),
      create(AttachmentSchema, {
        name: "shot.png",
        image: { blob: "image/s/turn/1/1", mediaType: "image/png", size: 3n, width: 4, height: 2 },
      }),
    ],
  });
  expect(turnPrompts(idle, [files], [], 0n, epoch)[0]).toMatchObject({
    text: "",
    files: ["notes.txt"],
    images: [{ blob: "image/s/turn/1/1", mediaType: "image/png", size: 3, width: 4, height: 2 }],
    live: false,
  });
});

test("prompts need a matching epoch, a visible start and a running or ended turn", () => {
  const turn = promptTurn({ outcome: { status: TurnStatus.FAILED } });
  expect(turnPrompts(running, [turn], [], 10n, new Uint8Array([9]))).toEqual([]);
  expect(turnPrompts(running, [turn], [], 12n, epoch)).toEqual([]);
  expect(turnPrompts(running, [promptTurn({ id: turnId(1n) })], [], 10n, epoch)).toEqual([]);
  expect(
    turnPrompts(
      create(SessionSchema, { state: SessionState.IDLE, turns: 2n }),
      [promptTurn()],
      [],
      10n,
      epoch,
    ),
  ).toEqual([]);
});

test("a turn's prompt shows as it leaves the queue, before it begins or its session's row says so", () => {
  // The session's row still says the turn before; the new turn's record,
  // not begun, has no place in the transcript yet.
  const behind = create(SessionSchema, { state: SessionState.IDLE, turns: 1n });
  const starting = promptTurn({ epoch: new Uint8Array(), start: 0n, startedMs: 0n });
  const prompts = turnPrompts(behind, [starting], [], 10n, epoch);
  expect(prompts).toMatchObject([{ id: `prompt:${turnId(2n)}`, text: "look", live: true }]);
  const got = conversation([agent("a1", "earlier")], [], "", undefined, [], prompts);
  expect(got.map((e) => e.id)).toEqual(["a1", `prompt:${turnId(2n)}`]);
  // Once it ended, an ended turn that never began is not shown out of place.
  const ended = promptTurn({
    epoch: new Uint8Array(),
    start: 0n,
    startedMs: 0n,
    outcome: { status: TurnStatus.FAILED },
  });
  expect(turnPrompts(behind, [ended], [], 10n, epoch)).toEqual([]);
});

test("compact turns have no prompt to show", () => {
  expect(turnPrompts(running, [promptTurn({ prompt: "" })], [], 10n, epoch)).toEqual([]);
  const ended = promptTurn({
    prompt: "",
    outcome: { status: TurnStatus.COMPLETED },
  });
  expect(turnPrompts(running, [ended], [], 10n, epoch)).toEqual([]);
});

test("send and stop follow the session state", () => {
  const idle = create(SessionSchema, { state: SessionState.IDLE });
  const running = create(SessionSchema, { state: SessionState.RUNNING });
  expect(canSend(idle, 0, "x")).toBe(true);
  expect(canSend(idle, 0, "  ")).toBe(false);
  expect(canSend(running, 0, "x")).toBe(true);
  expect(canSend(running, maxQueued, "x")).toBe(false);
  expect(canCancel(running)).toBe(true);
  expect(canCancel(idle)).toBe(false);
});

test("an idle session stays ready after a failed process start", () => {
  const idle = create(SessionSchema, {
    state: SessionState.IDLE,
    lastTurn: { status: TurnStatus.FAILED, error: "process could not start" },
  });
  expect(composerStatus(idle)).toBe("ready");
  expect(canCancel(idle)).toBe(false);
});

test("only turns that did not complete leave a notice", () => {
  const ended = (status: TurnStatus, error = "") =>
    turnNotice(create(SessionSchema, { state: SessionState.IDLE, lastTurn: { status, error } }));
  expect(ended(TurnStatus.COMPLETED)).toBeUndefined();
  expect(ended(TurnStatus.FAILED, "boom")).toEqual({
    key: "turn.failed",
    error: "boom",
    failed: true,
  });
  expect(ended(TurnStatus.CANCELLED)?.failed).toBe(false);
  expect(ended(TurnStatus.INTERRUPTED)?.key).toBe("turn.interrupted");
});

test("new sessions default to the first agent by id", () => {
  const agents = ["fake", "claude"].map((id) => create(AgentSchema, { id }));
  expect(defaultAgent(agents)).toBe("claude");
  expect(defaultAgent([])).toBeUndefined();
});

test("calls without a result from turns before the running one have ended", () => {
  const got = conversation(
    [call("c1", "t1"), user("u2", "next"), call("c2", "t2")],
    [call("c3", "t3")],
    "",
    1,
  );
  expect(got.map((e) => (e.kind === "tool" ? `${e.id}:${e.ended}` : e.kind))).toEqual([
    "c1:true",
    "message",
    "c2:false",
    "c3:false",
  ]);
});

test("the running turn starts where its record says, under the log's epoch", () => {
  const epoch = new Uint8Array([1, 2]);
  const running = create(SessionSchema, { state: SessionState.RUNNING, turns: 2n });
  const turns = [
    create(TurnSchema, {
      id: "0000000000000001",
      start: 0n,
      epoch,
      outcome: { status: TurnStatus.COMPLETED },
    }),
    create(TurnSchema, { id: "0000000000000002", start: 7n, epoch }),
  ];
  expect(runningTurnStart(running, turns, 2n, epoch)).toBe(5);
  // Another epoch, a view starting after the turn, an idle session or a
  // turn already ended locate nothing.
  expect(runningTurnStart(running, turns, 2n, new Uint8Array([9]))).toBeUndefined();
  expect(runningTurnStart(running, turns, 8n, epoch)).toBeUndefined();
  expect(
    runningTurnStart({ ...running, state: SessionState.IDLE }, turns, 0n, epoch),
  ).toBeUndefined();
  expect(runningTurnStart({ ...running, turns: 1n }, turns, 0n, epoch)).toBeUndefined();
});

test("a running compaction turn is told apart from a prompt's", () => {
  const s = create(SessionSchema, { state: SessionState.RUNNING, turns: 2n });
  const turns = [
    create(TurnSchema, { id: turnId(1n), outcome: { status: TurnStatus.COMPLETED } }),
    create(TurnSchema, { id: turnId(2n), compaction: true }),
  ];
  expect(compacting(s, turns)).toBe(true);
  // Not once it ended, nor when the running turn is another.
  expect(compacting({ ...s, state: SessionState.IDLE }, turns)).toBe(false);
  expect(compacting({ ...s, turns: 1n }, [create(TurnSchema, { id: turnId(1n) })])).toBe(false);
});

test("files the Node told the agent of show by name, apart from the text", () => {
  expect(
    attached("look\n\n[Attached: /u/named/ab/notes.txt]\n[Attached: /u/named/cd/a b.pdf]"),
  ).toEqual({
    text: "look",
    files: ["notes.txt", "a b.pdf"],
  });
  expect(attached("[Attached: /u/x.txt]")).toEqual({ text: "", files: ["x.txt"] });
  // Only at the end, as the Node writes them.
  expect(attached("[Attached: /u/x.txt]\nmore")).toEqual({
    text: "[Attached: /u/x.txt]\nmore",
    files: [],
  });
  const [e] = conversation(
    [
      create(ItemSchema, {
        id: "u1",
        kind: {
          case: "user",
          value: {
            text: "see\n\n[Attached: /u/n.txt]",
            images: [{ blob: "b", mediaType: "image/png", size: 3n }],
          },
        },
      }),
    ],
    [],
    "",
  );
  expect(e).toMatchObject({ text: "see", files: ["n.txt"], images: [{ blob: "b", size: 3 }] });
});

test("files alone can be sent, and wait with their message", () => {
  const idle = create(SessionSchema, { state: SessionState.IDLE });
  expect(canSend(idle, 0, "", 1)).toBe(true);
  expect(canSend(idle, 0, " ", 0)).toBe(false);
  expect(conversation([], [], "", undefined, ["n.txt"]).at(-1)).toMatchObject({
    id: "pending",
    text: "",
    files: ["n.txt"],
  });
});

const plan = (id: string, whole: boolean, steps: [string, string, PlanStatus][]): Item =>
  create(ItemSchema, {
    id,
    kind: {
      case: "plan",
      value: { whole, steps: steps.map(([id, text, status]) => ({ id, text, status })) },
    },
  });

test("plans are whole lists or changes to the steps by id", () => {
  const got = conversation(
    [
      plan("p1", true, [["", "old", PlanStatus.PENDING]]),
      plan("p2", false, [["1", "Write tests", PlanStatus.PENDING]]),
      plan("p3", false, [["2", "Fix parser", PlanStatus.PENDING]]),
      plan("p4", false, [
        ["1", "", PlanStatus.IN_PROGRESS],
        ["9", "", PlanStatus.COMPLETED],
      ]),
      plan("p5", false, [["2", "", PlanStatus.DELETED]]),
    ],
    [],
    "",
  );
  const steps = got.map((e) =>
    e.kind === "plan" ? e.steps.map((s) => `${s.text}=${s.status}`).join(",") : "",
  );
  expect(steps).toEqual([
    "old=pending",
    "old=pending,Write tests=pending",
    "old=pending,Write tests=pending,Fix parser=pending",
    "old=pending,Write tests=running,Fix parser=pending",
    "old=pending,Write tests=running",
  ]);
  const whole = conversation([plan("p6", true, [["", "a", PlanStatus.COMPLETED]])], [], "");
  expect(whole[0]?.kind === "plan" && whole[0].steps).toEqual([
    { key: "p6:0", text: "a", status: "done" },
  ]);
});

test("projects the Node tool identity independently of the agent tool kind", () => {
  const item = create(ItemSchema, {
    id: "call",
    kind: {
      case: "toolCall",
      value: { callId: "call", tool: "shell", nodeTool: "ask", input: "{}" },
    },
  });
  expect(conversation([item], [], "")[0]).toMatchObject({ nodeTool: "ask", input: "{}" });
});

test("images the agent read for a message join it in place of their mentions", () => {
  const shot = (id: string, to: string, path: string): Item =>
    create(ItemSchema, {
      id,
      kind: {
        case: "user",
        value: { text: `@${path}`, attachedTo: to, images: [{ mediaType: "image/png", blob: id }] },
      },
    });
  const out = conversation(
    [
      user("u", "look at these @/a/one.png and @/a/two.png please"),
      shot("a1", "u", "/a/one.png"),
      // The second names the first, which came before it.
      shot("a2", "a1", "/a/two.png"),
      // One whose message is not in view shows on its own.
      shot("a3", "gone", "/a/three.png"),
    ],
    [],
    "",
  );
  expect(
    out.map((e) => (e.kind === "message" ? [e.id, e.text, e.images?.length] : e.kind)),
  ).toEqual([
    ["u", "look at these and please", 2],
    ["a3", "@/a/three.png", 1],
  ]);
  expect(withoutMention("see @/a/b.pngx", "@/a/b.png")).toBe("see @/a/b.pngx");
});

test("turn prompts survive transcript lag and ignore external turns when the session row lags", () => {
  const behind = create(SessionSchema, { state: SessionState.IDLE, turns: 1n });
  const turn = promptTurn({ unrecorded: false });
  const external = create(TurnSchema, { id: "x0000000000000001", external: true });
  const before = [agent("a1", "earlier")];
  const prompts = turnPrompts(behind, [turn, external], [], 10n, epoch, before);
  expect(conversation(before, [], "", undefined, [], prompts).map((e) => e.id)).toEqual([
    "a1",
    `prompt:${turnId(2n)}`,
  ]);
  const after = [...before, user("u2", "look")];
  const replaced = turnPrompts(behind, [turn, external], [], 10n, epoch, after);
  expect(replaced).toEqual([]);
  expect(conversation(after, [], "", undefined, [], replaced).map((e) => e.id)).toEqual([
    "a1",
    "u2",
  ]);
});

test("a message that failed before its turn began remains after the earlier transcript", () => {
  const idle = create(SessionSchema, { state: SessionState.IDLE, turns: 2n });
  const failed = promptTurn({
    start: 11n,
    end: 11n,
    startedMs: 0n,
    outcome: { status: TurnStatus.FAILED, error: "provider removed" },
  });
  const before = [agent("a1", "earlier")];
  const prompts = turnPrompts(idle, [failed], [], 10n, epoch, before);
  expect(prompts).toMatchObject([{ text: "look", at: 1, live: false }]);
  expect(conversation(before, [], "", undefined, [], prompts).map((e) => e.id)).toEqual([
    "a1",
    `prompt:${turnId(2n)}`,
  ]);
});

test.each([11n, 12n])("a later turn at %s cannot record an interrupted turn's prompt", (start) => {
  const idle = create(SessionSchema, { state: SessionState.IDLE, turns: 3n });
  const interrupted = promptTurn({ outcome: { status: TurnStatus.INTERRUPTED } });
  const next = promptTurn({
    id: turnId(3n),
    start,
    startedMs: 2n,
    prompt: "next",
    unrecorded: false,
    end: start + 1n,
    outcome: { status: TurnStatus.COMPLETED },
  });
  const transcript = [
    agent("earlier", "earlier"),
    ...(start === 12n ? [agent("work", "interrupted work")] : []),
    user("later", "next"),
  ];
  const records = [next, interrupted];
  // Restored records have no transient client history to help locate the boundary.
  const restored = records.map((r) => fromBinary(TurnSchema, toBinary(TurnSchema, r)));
  for (const turns of [records, restored]) {
    const prompts = turnPrompts(idle, turns, [], 10n, epoch, transcript);
    expect(prompts.map((p) => p.id)).toEqual([`prompt:${turnId(2n)}`]);
    const entries = conversation(transcript, [], "", undefined, [], prompts);
    expect(
      entries.flatMap((e) => (e.kind === "message" && e.role === "user" ? [e.text] : [])),
    ).toEqual(["look", "next"]);
  }
});

test("a Node-scheduled resume stays pending and can be stopped", () => {
  const s = create(SessionSchema, {
    state: SessionState.IDLE,
    lastTurn: { status: TurnStatus.FAILED, error: "synthetic" },
    retry: { attempt: 1, of: 1 },
  });
  expect(turnNotice(s)).toBeUndefined();
  expect(composerStatus(s)).toBe("running");
  expect(canCancel(s)).toBe(true);
});

test("a watch wake comes from its Node turn metadata, never from the text alone", () => {
  const text = '<vandra-watch id="watch">output</vandra-watch>';
  const epoch = new Uint8Array([1]);
  const session = create(SessionSchema, { turns: 1n, state: SessionState.IDLE });
  const record = create(TurnSchema, {
    id: turnId(1n),
    startedMs: 1n,
    epoch,
    start: 0n,
    end: 1n,
    prompt: text,
    outcome: { status: TurnStatus.COMPLETED },
    watch: { id: "watch", name: "Check build", output: "output", reason: "exited", exit: 0 },
  });
  const transcript = [user("recorded", text), user("lookalike", text)];
  const recordedPrompts = turnPrompts(session, [record], [], 0n, epoch, transcript);
  const recorded = conversation(transcript, [], "", undefined, [], recordedPrompts);
  expect(recorded).toHaveLength(2);
  expect(recorded[0]).toMatchObject({ id: "recorded", watch: record.watch });
  expect(recorded[1]).not.toHaveProperty("watch");
  const unrecorded = turnPrompts(session, [record], [], 0n, epoch);
  expect(conversation([], [], "", undefined, [], unrecorded)).toEqual([
    expect.objectContaining({ id: `prompt:${record.id}`, watch: record.watch }),
  ]);
});

const viaCI = { id: "0011223344556677", name: "ci" };

test("a message sent with a token is marked for the reader where the transcript holds it", () => {
  const records = [
    promptTurn({
      unrecorded: false,
      viaToken: viaCI,
      tokenSteers: [
        { text: "go on", viaToken: viaCI },
        { text: "go on", viaToken: viaCI },
      ],
    }),
  ];
  // u2 is the turn's prompt; u3 and u5 were given to it with the token,
  // u4, of the same words, from a device between them; u0 is of a turn
  // before.
  const transcript = [
    user("u0", "go on"),
    user("u2", "look"),
    user("u3", "go on"),
    agent("a", "working"),
    user("u4", "stop"),
    user("u5", "go on"),
    user("u6", "go on"),
  ];
  const prompts = turnPrompts(running, records, [], 10n, epoch, transcript);
  const marks = Object.fromEntries(
    conversation(transcript, [], "", undefined, [], prompts).flatMap((e) =>
      e.kind === "message" && e.role === "user" ? [[e.id, e.viaToken]] : [],
    ),
  );
  expect(marks).toEqual({
    u0: undefined,
    u2: "ci",
    u3: "ci",
    u4: undefined,
    u5: "ci",
    u6: undefined,
  });
});

test("a token's message is marked before it is recorded, and while the turn streams it", () => {
  const unrecorded = turnPrompts(running, [promptTurn({ viaToken: viaCI })], [], 10n, epoch);
  expect(unrecorded).toMatchObject([{ id: `prompt:${turnId(2n)}`, viaToken: "ci", text: "look" }]);
  const live = [user("l1", "look"), user("l2", "faster")];
  const records = [
    promptTurn({ viaToken: viaCI, tokenSteers: [{ text: "faster", viaToken: viaCI }] }),
  ];
  const got = conversation(
    [],
    live,
    "",
    undefined,
    [],
    turnPrompts(running, records, live, 10n, epoch),
  );
  expect(got.map((e) => (e.kind === "message" ? [e.id, e.viaToken] : [e.id]))).toEqual([
    ["l1", "ci"],
    ["l2", "ci"],
  ]);
});

test("a message sent before tokens were marked, or from a device, carries no mark", () => {
  const transcript = [user("u1", "earlier"), user("u2", "look")];
  for (const records of [
    [promptTurn({ unrecorded: false })],
    [promptTurn({ unrecorded: false, tokenSteers: [] })],
  ]) {
    const prompts = turnPrompts(running, records, [], 10n, epoch, transcript);
    expect(
      conversation(transcript, [], "", undefined, [], prompts).some(
        (e) => e.kind === "message" && e.viaToken !== undefined,
      ),
    ).toBe(false);
  }
});
