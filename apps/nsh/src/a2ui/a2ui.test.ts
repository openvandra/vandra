import { create } from "@bufbuild/protobuf";
import {
  type Item,
  ItemSchema,
  newId,
  ToolCallSchema,
  ToolKind,
  ToolResultSchema,
  UserMessageSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { formatActionReply } from "./action.ts";
import { receipt } from "./receipt.ts";
import { A2uiReplyController } from "./reply.ts";
import { collectA2uiTranscript, isUiShowTool, needsEarlierCardHistory } from "./transcript.ts";

function uiPair(callId: string, tool: string, output: string): Item[] {
  return [
    create(ItemSchema, {
      id: `call-${callId}`,
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, {
          callId,
          tool,
          nodeTool: "ui_show",
          title: "ui_show",
          kind: ToolKind.UNSPECIFIED,
        }),
      },
    }),
    create(ItemSchema, {
      id: `res-${callId}`,
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, { callId, output }),
      },
    }),
  ];
}

test("recognizes ui_show tool variants", () => {
  expect(isUiShowTool("ui_show")).toBe(true);
  expect(isUiShowTool("mcp__vandra__ui_show")).toBe(true);
  expect(isUiShowTool("vandra.ui_show")).toBe(true);
  expect(isUiShowTool("file_show")).toBe(false);
  expect(isUiShowTool("execute", "ui_show")).toBe(true);
});

test("formats resolved display values as an ordinary reply", () => {
  const action = formatActionReply({
    name: "deploy",
    label: "Deploy",
    visibleValues: ["Release target: Production", "Notify: Yes", "Note: After checks"],
    displayContext: { env: ["Production"], notify: true, note: "After checks" },
  });
  expect(action).toEqual({
    summary: "Deploy (Release target: Production, Notify: Yes, Note: After checks)",
    replyText: "Selected: Deploy (Release target: Production, Notify: Yes, Note: After checks)",
  });
});

test("supports partial arrival (data before components) and deleteSurface", () => {
  const items: Item[] = [
    ...uiPair(
      "c1",
      "ui_show",
      JSON.stringify({
        text: "Waiting",
        a2ui: {
          version: "1.0",
          surfaceId: "s_part",
          messages: [
            { version: "1.0", createSurface: { surfaceId: "s_part" } },
            {
              version: "1.0",
              updateDataModel: { surfaceId: "s_part", path: "/title", value: "Step 1 ready" },
            },
          ],
        },
      }),
    ),
  ];

  let map = collectA2uiTranscript(items);
  expect(map.size).toBe(1);
  const first = map.get("call-c1")!;
  expect(first.messages).toContain("Step 1 ready");
  // Later updateComponents arrives for the same surfaceId.
  items.push(
    ...uiPair(
      "c2",
      "ui_show",
      JSON.stringify({
        text: "Step 1 ready",
        a2ui: {
          version: "1.0",
          surfaceId: "s_part",
          messages: [
            {
              version: "1.0",
              updateComponents: {
                surfaceId: "s_part",
                components: [{ id: "root", component: "Text", text: { "@path": "/title" } }],
              },
            },
          ],
        },
      }),
    ),
  );
  map = collectA2uiTranscript(items);
  expect(map.get("call-c1")?.messages).toContain("updateComponents");

  // deleteSurface removes it completely.
  items.push(
    ...uiPair(
      "c3",
      "ui_show",
      JSON.stringify({
        text: "Removed",
        a2ui: {
          version: "1.0",
          surfaceId: "s_part",
          messages: [{ version: "1.0", deleteSurface: { surfaceId: "s_part" } }],
        },
      }),
    ),
  );
  map = collectA2uiTranscript(items);
  expect(map.size).toBe(0);
});

test("reply controller transitions optimistically, blocks duplicate submits, retries failures, and tolerates hanging Node", async () => {
  const ctrl = new A2uiReplyController();
  const sent: string[] = [];

  // 1. Offline failure then retry succeeds.
  let shouldFail = true;
  const flakySend = async (text: string) => {
    sent.push(text);
    if (shouldFail) throw new Error("Node disconnected");
  };

  expect(ctrl.submit("card-1", "Staging", "Selected: Staging", flakySend)).toBe(true);
  // Immediately optimistic, duplicate click blocked.
  expect(ctrl.get("card-1")?.status).toBe("sending");
  expect(ctrl.submit("card-1", "Production", "Selected: Production", flakySend)).toBe(false);

  await new Promise((r) => setTimeout(r, 10));
  expect(ctrl.get("card-1")?.status).toBe("failed");
  expect(ctrl.get("card-1")?.error).toContain("Node disconnected");

  shouldFail = false;
  expect(ctrl.retry("card-1", flakySend)).toBe(true);
  expect(ctrl.retry("card-1", flakySend)).toBe(false); // duplicate retry blocked while in flight
  await new Promise((r) => setTimeout(r, 10));
  expect(ctrl.get("card-1")?.status).toBe("sent");
  expect(sent).toEqual(["Selected: Staging", "Selected: Staging"]);

  // 2. Hanging Node (never resolves) stays non-blocking and blocks re-submit.
  const hangingSend = () => new Promise<void>(() => {});
  expect(ctrl.submit("card-2", "Yes", "Selected: Yes", hangingSend)).toBe(true);
  expect(ctrl.get("card-2")?.status).toBe("sending");
  expect(ctrl.submit("card-2", "No", "Selected: No", hangingSend)).toBe(false);

  // 3. Read-only (no sendFn) refuses submission.
  expect(ctrl.submit("card-3", "A", "Selected: A", undefined)).toBe(false);
  expect(ctrl.get("card-3")).toBeUndefined();
});

test("reconciles cross-device answered state from synced transcript UserMessage", () => {
  const items: Item[] = [
    ...uiPair(
      "c1",
      "mcp__vandra__ui_show",
      JSON.stringify({
        text: "Pick one",
        a2ui: {
          version: "1.0",
          surfaceId: "pick_1",
          messages: [
            {
              version: "1.0",
              createSurface: {
                surfaceId: "pick_1",
                components: [{ id: "root", component: "Text", text: "Pick one" }],
              },
            },
          ],
        },
      }),
    ),
    create(ItemSchema, {
      id: "u2",
      kind: {
        case: "user",
        value: create(UserMessageSchema, { text: "Selected: Staging" }),
      },
    }),
  ];

  const map = collectA2uiTranscript(items);
  expect(map.get("call-c1")?.answeredSummary).toBe("Staging");
});

test("an unconfirmed write becomes uncertain without a duplicate send", async () => {
  const controller = new A2uiReplyController(10);
  let writes = 0;
  controller.submit("card", "One", "Selected: One", () => {
    writes++;
    return new Promise<void>(() => {});
  });
  await new Promise((r) => setTimeout(r, 60));
  expect(controller.get("card")?.status).toBe("uncertain");
  expect(controller.get("card")?.error).toContain("uncertain");
  expect(controller.retry("card", async () => {})).toBe(false);
  expect(writes).toBe(1);
});

test("a queued custom reply belongs only to its own card and cancellation unlocks it", () => {
  const pair = (id: string) =>
    uiPair(
      id,
      "ui_show",
      JSON.stringify({
        a2ui: { surfaceId: id, messages: [{ version: "1.0", createSurface: { surfaceId: id } }] },
      }),
    );
  const items = [...pair("a"), ...pair("b")];
  const queued = [{ text: "Other message" }, { text: "Skip for now", sentId: receipt("call-a:a") }];
  const cards = collectA2uiTranscript(items, [], queued);
  expect(cards.get("call-a")?.answeredSummary).toBe("Skip for now");
  expect(cards.get("call-b")?.answeredSummary).toBeUndefined();
  expect(collectA2uiTranscript(items, [], []).get("call-a")?.answeredSummary).toBeUndefined();
});

test("outbox rejection allows retry but uncertainty waits for a mirrored result", async () => {
  const ctrl = new A2uiReplyController();
  let sentId = "";
  const send = async (_text: string, id: string) => {
    sentId = id;
    return "persisted" as const;
  };
  ctrl.submit("key", "Go", "Selected: Go", send);
  await Promise.resolve();
  const row = {
    id: "write",
    cardReply: true,
    session: "demo",
    text: "Selected: Go",
    sentId,
    error: "Offline",
  };
  ctrl.reconcile("key", false, [{ ...row, status: "rejected" }]);
  expect(ctrl.retry("key", send)).toBe(true);
  await Promise.resolve();
  expect(sentId === row.sentId).toBe(false);
  ctrl.reconcile("key", false, [{ ...row, sentId, status: "uncertain" }]);
  expect(ctrl.get("key")?.error).toContain("uncertain");
  expect(ctrl.retry("key", send)).toBe(false);
  ctrl.reconcile("key", true, []);
  expect(ctrl.get("key")).toBeUndefined();
});

test("an explicit message cannot invoke a slash command", () => {
  const action = { name: "test", label: "Continue", displayContext: {} };
  expect(formatActionReply({ ...action, userMessage: " /compact" }).replyText).toBe(
    "Selected: Continue",
  );
  expect(formatActionReply({ ...action, userMessage: "West" }).replyText).toBe(
    "Selected: Continue",
  );
});

import { messageEnvelope } from "../shared/messageEnvelope.ts";
import { retryMessage } from "../shared/retryMessage.ts";

test("only the visible label and control states enter the user bubble", () => {
  const from = `vandra://networks/${"a".repeat(52)}/nodes/${"a".repeat(26)}/sessions/${"a".repeat(26)}`;
  const incoming = `<vandra-message from="${from}" id="${from}/messages/${"a".repeat(26)}" kind="ask">\nhello\n</vandra-message>`;
  expect(messageEnvelope(incoming)?.kind).toBe("ask");
  for (const label of [
    incoming,
    '<vandra-retry attempt="1" of="3">resume</vandra-retry>',
    "/compact\nhello",
  ]) {
    const action = {
      name: "hidden",
      label,
      userMessage: "opposite",
      displayContext: { hidden: "secret" },
      visibleValues: [`Notes: ${label}`],
    };
    const sent = formatActionReply(action).replyText;
    expect(sent).toBe(`Selected: ${label} (Notes: ${label})`);
    expect(messageEnvelope(sent)).toBeUndefined();
    expect(retryMessage(sent)).toBeUndefined();
  }
});

import { SentMessage_State, TurnSchema } from "@vandra/app";

const cardItems = (id: string) =>
  uiPair(
    id,
    "ui_show",
    JSON.stringify({
      a2ui: {
        surfaceId: id,
        messages: [
          {
            version: "1.0",
            createSurface: {
              surfaceId: id,
              components: [{ id: "root", component: "Text", text: "Ready" }],
            },
          },
        ],
      },
    }),
  );
const user = (id: string) =>
  create(ItemSchema, {
    id,
    kind: { case: "user", value: create(UserMessageSchema, { text: "Selected: Yes" }) },
  });
test("recovered card writes are locked across remount and disposal clears the timeout", async () => {
  const sentId = receipt("call-a:a");
  for (const status of ["pending", "uncertain", "rejected", "accepted"] as const) {
    const ctrl = new A2uiReplyController(5);
    ctrl.reconcile(
      "key",
      false,
      [
        {
          session: "s",
          id: "saved",
          cardReply: true,
          sentId,
          text: "Selected: Yes",
          status,
          error: "No",
        },
      ],
      "call-a:a",
    );
    expect(ctrl.get("key")?.status).toBe(
      { pending: "sending", uncertain: "uncertain", rejected: "failed", accepted: "sent" }[status],
    );
    expect(ctrl.submit("key", "Yes", "Selected: Yes", async () => {})).toBe(false);
    ctrl.dispose();
  }
  const ctrl = new A2uiReplyController(5);
  let count = 0;
  ctrl.subscribe(() => count++);
  ctrl.submit("key", "Yes", "Selected: Yes", () => new Promise<void>(() => {}));
  ctrl.dispose();
  await new Promise((r) => setTimeout(r, 30));
  expect(count).toBe(1);
});
test("the first answer wins and a started queue receipt bridges the mirror gap", () => {
  const items = cardItems("a");
  const sentId = receipt("call-a:a");
  const map = collectA2uiTranscript(
    items,
    [],
    [
      { sentId, text: "Selected: First" },
      { sentId: receipt("call-a:a"), text: "Selected: Second" },
    ],
  );
  expect(map.get("call-a")?.answeredSummary).toBe("First");
  const bridge = (state: SentMessage_State) =>
    collectA2uiTranscript(items, [], [], { sent: [{ sentId, state }] }).get("call-a");
  expect(bridge(SentMessage_State.STARTED)?.answeredSummary).toBeTruthy();
  expect(bridge(SentMessage_State.REMOVED)?.answeredSummary).toBeUndefined();
});
test("distinct items, pending turns and queued replies can have identical words", () => {
  const a = create(TurnSchema, {
    id: "t1",
    prompt: "Selected: Yes",
    sentId: receipt("call-a:a"),
    start: 2n,
    end: 3n,
  });
  const b = create(TurnSchema, { id: "t2", prompt: a.prompt, start: 5n });
  const items = [...cardItems("a"), user("one"), ...cardItems("b")];
  const byItem = new Map([["one", a]]);
  for (const cards of [
    collectA2uiTranscript([...items, user("two")], [a], [], { byItem }),
    collectA2uiTranscript(items, [a, b], [], { byItem }),
    collectA2uiTranscript(items, [a], [{ text: a.prompt }], { byItem }),
  ]) {
    expect(cards.get("call-a")?.answeredSummary).toBe("Yes");
    expect(cards.get("call-b")?.answeredSummary).toBe("Yes");
  }
  expect(
    collectA2uiTranscript(items, [a], [], { byItem }).get("call-b")?.answeredSummary,
  ).toBeUndefined();
});
const batch = (call: string, commands: Record<string, unknown>[]) =>
  uiPair(
    call,
    "ui_show",
    JSON.stringify({
      a2ui: { surfaceId: "a", messages: commands.map((c) => ({ version: "1.0", ...c })) },
    }),
  );
test("rejected batches preserve prior content and ordered deletes remove the original anchor", () => {
  const initial = cardItems("a");
  const start = collectA2uiTranscript(initial).get("call-a")!.messages;
  for (const commands of [
    [{ updateDataModel: { surfaceId: "a", value: "界".repeat(10900) } }],
    Array.from({ length: 16 }, () => ({ updateDataModel: { surfaceId: "a", value: 1 } })),
    [
      {
        updateComponents: {
          surfaceId: "a",
          components: Array.from({ length: 64 }, (_, i) => ({ component: "Text", id: `n${i}` })),
        },
      },
    ],
  ]) {
    const before = collectA2uiTranscript([...initial, ...batch("update", commands)]).get("call-a")!;
    expect(before.messages).toBe(start);
    expect(before.warning).toBeTruthy();
  }
  const del = { deleteSurface: { surfaceId: "a" } };
  const make = { createSurface: { surfaceId: "a" } };
  for (const commands of [[del], [make, del], [del, make]]) {
    const cards = collectA2uiTranscript([...initial, ...batch("next", commands)]);
    expect(cards.has("call-a")).toBe(false);
    expect(cards.has("call-next")).toBe(commands.at(-1) === make);
  }
});
test("twenty unchanged cards retain identity through streaming and a single answer", () => {
  const items = Array.from({ length: 20 }, (_, i) => cardItems(String(i))).flat();
  const cache = new Map();
  let parses = 0;
  const render = (i: number, queue: { sentId: string; text: string }[] = []) =>
    collectA2uiTranscript([...items, create(ItemSchema, { id: `tail-${i}` })], [], queue, {
      cache,
      onParse: () => parses++,
    });
  const first = render(0);
  for (let i = 1; i <= 30; i++) {
    const next = render(i);
    for (const [key, entry] of first) expect(next.get(key)).toBe(entry);
  }
  expect(parses).toBe(20);
  const answered = render(31, [{ sentId: receipt("call-7:7"), text: "Selected: Yes" }]);
  expect([...answered].filter(([key, v]) => first.get(key) !== v).length).toBe(1);
  expect(parses).toBe(20);
});

test("older rejections cannot offer retry over an unresolved durable answer", async () => {
  const card = "call-1:surface";
  const row = {
    id: "old",
    cardReply: true,
    session: "demo",
    sentId: receipt(card),
    status: "rejected" as const,
    text: "Selected: Go",
    error: "Rejected",
  };
  const ctrl = new A2uiReplyController();
  ctrl.reconcile(
    "key",
    false,
    [row, { ...row, id: "new", sentId: receipt(card), status: "uncertain" }],
    card,
  );
  expect(ctrl.get("key")?.status).toBe("uncertain");
  expect(ctrl.retry("key", async () => {})).toBe(false);
  ctrl.dispose();
});
test("failed dismissal preserves rejection while another device can finish the card", async () => {
  const ctrl = new A2uiReplyController();
  const card = "call-1:surface";
  const row = {
    id: "old",
    cardReply: true,
    session: "demo",
    sentId: receipt(card),
    status: "rejected" as const,
    text: "Selected: Go",
    error: "Rejected",
  };
  ctrl.reconcile("key", false, [row], card);
  ctrl.edit("key", async () => {
    throw new Error("Storage unavailable");
  });
  await Promise.resolve();
  expect(ctrl.get("key")?.status).toBe("failed");
  expect(ctrl.get("key")?.failedWrite).toBe("old");
  ctrl.edit("key", async () => {
    ctrl.reconcile("key", true, [], card);
  });
  await Promise.resolve();
  expect(ctrl.get("key")).toBeUndefined();
  expect(ctrl.retry("key", async () => {})).toBe(false);
  ctrl.dispose();
});

test("dismissed uncertain, stale and rejected writes release their cards", () => {
  for (const status of ["uncertain", "stale", "rejected"] as const) {
    const c = new A2uiReplyController();
    c.reconcile("a", false, [
      {
        id: "held",
        cardReply: true,
        session: "s",
        sentId: receipt("a"),
        text: "Selected: Go",
        status,
        error: "offline",
      },
    ]);
    expect(c.get("a")).toBeTruthy();
    c.reconcile("a", false, []);
    expect(c.get("a")).toBeUndefined();
    c.dispose();
  }
});
for (const source of ["queue", "turn", "history"]) {
  test(`a Selected reply with an ordinary random id locks the preceding card in ${source}`, () => {
    let sentId = newId();
    while (sentId.startsWith("ui")) sentId = newId();
    const turn = create(TurnSchema, { id: "reply", sentId, prompt: "Selected: Yes", start: 4n });
    const prior = [...cardItems("first"), ...cardItems("near")];
    const later = cardItems("later");
    const items = [...prior, ...later];
    const cards =
      source === "queue"
        ? collectA2uiTranscript(prior, [], [{ sentId, text: turn.prompt }])
        : source === "turn"
          ? collectA2uiTranscript(items, [turn], [], {
              offsets: new Map(items.map((item, i) => [item.id, BigInt(i)])),
            })
          : collectA2uiTranscript([...prior, user("reply-item"), ...later], [turn], [], {
              byItem: new Map([["reply-item", turn]]),
            });
    expect(cards.get("call-near")?.answeredSummary).toBe("Yes");
    expect(cards.get("call-first")?.answeredSummary).toBeUndefined();
    expect(cards.get("call-later")?.answeredSummary).toBeUndefined();
  });
}

test("a missing tagged card never lends its reply to another card", () => {
  const sentId = receipt("call-a:a");
  const turn = create(TurnSchema, { id: "turn", sentId, prompt: "Selected: Yes" });
  for (const items of [
    [
      ...cardItems("z"),
      ...cardItems("a"),
      ...batch("delete", [{ deleteSurface: { surfaceId: "a" } }]),
    ],
    [...cardItems("a"), ...batch("new", [{ createSurface: { surfaceId: "a" } }])],
    cardItems("b"),
  ]) {
    for (const map of [
      collectA2uiTranscript(items, [], [{ sentId, text: turn.prompt }]),
      collectA2uiTranscript(items, [turn]),
      collectA2uiTranscript([...items, user("answer")], [turn], [], {
        byItem: new Map([["answer", turn]]),
      }),
    ])
      expect([...map.values()].some((c) => c.answeredSummary)).toBe(false);
    expect(
      [...collectA2uiTranscript(items, [], [{ text: turn.prompt }]).values()][0].answeredSummary,
    ).toBe("Yes");
  }
});
test("a stale update cannot replace a read-only report", () => {
  const original = uiPair(
    "report",
    "ui_show",
    JSON.stringify({
      a2ui: {
        surfaceId: "a",
        catalogMessages: [
          {
            version: "1.0",
            createSurface: {
              surfaceId: "a",
              catalogId: "urn:agentui:data:1",
              components: [
                {
                  id: "root",
                  component: "Table",
                  title: "Report",
                  columns: ["City"],
                  rows: [["Paris"]],
                },
              ],
            },
          },
        ],
      },
    }),
  );
  const before = collectA2uiTranscript(original).get("call-report")!;
  const after = collectA2uiTranscript([
    ...original,
    ...batch("next", [{ updateDataModel: { surfaceId: "a", value: {} } }]),
  ]).get("call-report")!;
  expect(after.messages).toBe(before.messages);
  expect(after.readOnly).toBe(true);
  expect(after.warning).toBeTruthy();
});

import { captureText, liveText } from "../client/live-text.ts";

test("card folding leaves a running tool's live buffer to its streaming reader", () => {
  const running = uiPair("stream", "ui_show", "partial");
  const item = running[1];
  if (item.kind.case !== "toolResult") throw new Error("missing result");
  item.kind.value.running = true;
  const append = captureText(item, new Set())!;
  const buffer = liveText(item.kind.value)!;
  let reads = 0;
  const full = buffer.full.bind(buffer);
  buffer.full = () => {
    reads++;
    return full();
  };
  for (const part of [" one", " two", " three"]) {
    append(part);
    expect(collectA2uiTranscript(running).size).toBe(0);
  }
  expect(reads).toBe(0);
  expect(full()).toBe("partial one two three");
});

test("a live user matched by prompt placement uses its receipt before it has a log offset", () => {
  const live = user("live");
  const turn = create(TurnSchema, {
    id: "1",
    sentId: receipt("call-a:a"),
    prompt: "Selected: Yes",
  });
  const placement = { byItem: new Map(), liveMatches: new Map([[live.id, turn]]) };
  const answers = collectA2uiTranscript(
    [...cardItems("a"), ...cardItems("b"), live],
    [turn],
    [],
    placement,
  );
  expect(answers.get("call-a")?.answeredSummary).toBe("Yes");
  expect(answers.get("call-b")?.answeredSummary).toBeUndefined();
});

test("The draft limit evicts the least recently edited answered card first", () => {
  const ctrl = new A2uiReplyController();
  const items = Array.from({ length: 66 }, (_, i) => cardItems(String(i))).flat();
  const key = (i: number) => `call-${i}:${i}`;
  const history = collectA2uiTranscript(
    items,
    [],
    [3, 4].map((i) => ({ sentId: receipt(key(i)), text: "Selected: Yes" })),
  );
  const save = (i: number) => ctrl.saveEdits(key(i), history.get(`call-${i}`)!, "draft");
  for (let i = 0; i < 64; i++) save(i);
  ctrl.syncDrafts(history, []);
  save(64);
  expect(ctrl.edits(key(3))).toBeUndefined();
  expect(ctrl.edits(key(4))).toBe("draft");
  ctrl.syncDrafts(collectA2uiTranscript(items), []);
  save(0);
  save(65);
  expect(ctrl.edits(key(1))).toBeUndefined();
  expect(ctrl.edits(key(0))).toBe("draft");
  expect(ctrl.edits(key(4))).toBe("draft");
  ctrl.dispose();
});

test("An empty edit list frees a draft slot while an intentionally blank value survives", () => {
  const ctrl = new A2uiReplyController();
  const history = collectA2uiTranscript(
    Array.from({ length: 65 }, (_, i) => cardItems(String(i))).flat(),
  );
  const save = (i: number, edits: unknown[]) =>
    ctrl.saveEdits(String(i), history.get(`call-${i}`)!, JSON.stringify([String(i), edits]));
  for (let i = 0; i < 64; i++) save(i, [[null, "note", i === 0 ? "" : "draft"]]);
  save(63, []);
  save(64, [[null, "note", "new"]]);
  expect(ctrl.edits("0")).toBe(JSON.stringify(["0", [[null, "note", ""]]]));
  expect(ctrl.edits("63")).toBeUndefined();
  expect(ctrl.edits("64")).toBeTruthy();
  ctrl.dispose();
});

test("Only the submitted receipt clears a draft even when the card is off the loaded page", () => {
  const ctrl = new A2uiReplyController();
  const key = "call-a:a";
  const items = cardItems("a");
  const card = collectA2uiTranscript(items).get("call-a")!;
  ctrl.saveEdits(key, card, "draft");
  ctrl.submit(key, "Yes", "Selected: Yes", async () => "persisted" as const);
  const sentId = ctrl.get(key)!.sentId;
  for (const history of [
    collectA2uiTranscript([...items, user("guess")]),
    collectA2uiTranscript(items, [], [{ sentId: receipt(key), text: "Selected: Yes" }]),
    collectA2uiTranscript([]),
  ]) {
    ctrl.syncDrafts(history, []);
    expect(ctrl.edits(key)).toBe("draft");
  }
  ctrl.syncDrafts(collectA2uiTranscript([], [], [{ sentId, text: "Selected: Yes" }]), []);
  expect(ctrl.edits(key)).toBeUndefined();
  ctrl.dispose();
});

test("A delete on a later page forgets the old draft but never the replacement", () => {
  const ctrl = new A2uiReplyController();
  const old = collectA2uiTranscript(cardItems("a")).get("call-a")!;
  const later = collectA2uiTranscript([
    ...batch("delete", [{ deleteSurface: { surfaceId: "a" } }]),
    ...batch("again", [{ createSurface: { surfaceId: "a" } }]),
  ]);
  ctrl.saveEdits("old", old, "before");
  ctrl.saveEdits("new", later.get("call-again")!, "after");
  ctrl.syncDrafts(later, []);
  expect(ctrl.edits("old")).toBeUndefined();
  expect(ctrl.edits("new")).toBe("after");
  ctrl.clearDrafts();
  expect(ctrl.edits("new")).toBeUndefined();
  ctrl.dispose();
});

test("Loading the creation restores the original receipt even if older pages remain", () => {
  const cache = new Map();
  const update = batch("next", [
    {
      updateComponents: {
        surfaceId: "a",
        components: [{ id: "root", component: "Text", text: "Next" }],
      },
    },
  ]);
  const queue = [{ sentId: receipt("call-a:a"), text: "Selected: Yes" }];
  const tail = collectA2uiTranscript(update, [], queue, { cache }).get("call-next");
  const full = collectA2uiTranscript([...cardItems("a"), ...update], [], queue, { cache }).get(
    "call-a",
  );
  for (const page of [
    { moreHistory: true, historyLimited: false },
    { moreHistory: false, historyLimited: true },
    { moreHistory: false, historyLimited: false, transcriptBase: 10n },
  ]) {
    expect(needsEarlierCardHistory(tail, page)).toBe(true);
    expect(needsEarlierCardHistory(full, page)).toBe(false);
  }
  expect(needsEarlierCardHistory(tail, { moreHistory: false, historyLimited: false })).toBe(false);
  expect(full?.answeredSummary).toBe("Yes");
});
