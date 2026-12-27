import { create, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import {
  QueuedMessageSchema,
  QueueIndexSchema,
  SentMessage_State,
  TranslationCacheSchema,
  TranslationCopySchema,
} from "./gen/vandra/app/v1/app_pb.ts";
import { decodeQueue, emptyQueue } from "./queue.ts";

const entry = (id: bigint, text: string) => ({
  id: id.toString(16).padStart(16, "0"),
  data: toBinary(QueuedMessageSchema, create(QueuedMessageSchema, { id, text })),
});
const index = (order: bigint[], starting?: string) => ({
  id: "index",
  data: toBinary(
    QueueIndexSchema,
    create(QueueIndexSchema, {
      order,
      ...(starting ? { starting: { id: 9n, text: starting } } : {}),
    }),
  ),
});

test("orders entries by the index and skips ones not arrived yet", () => {
  const q = decodeQueue([entry(2n, "second"), entry(3n, "third"), index([3n, 8n, 2n], "first")]);
  expect(q.entries.map((e) => e.text)).toEqual(["third", "second"]);
  expect(q.starting?.text).toBe("first");
});

test("says the queue waits for earlier work", () => {
  const waiting = {
    id: "index",
    data: toBinary(
      QueueIndexSchema,
      create(QueueIndexSchema, { order: [1n], waitingForEarlierWork: true }),
    ),
  };
  expect(decodeQueue([entry(1n, "held"), waiting]).waitingForEarlierWork).toBe(true);
  expect(decodeQueue([entry(1n, "first"), index([1n])]).waitingForEarlierWork).toBe(false);
});

test("reads no queue before the index arrives", () => {
  expect(decodeQueue([entry(1n, "first")])).toEqual(emptyQueue);
});

test("reads durable sent outcomes after all queue entries have gone", () => {
  const q = decodeQueue([
    {
      id: "index",
      data: toBinary(
        QueueIndexSchema,
        create(QueueIndexSchema, {
          sent: [
            { sentId: "removed", state: SentMessage_State.REMOVED },
            { sentId: "steered", state: SentMessage_State.STEERED, turn: "1" },
          ],
        }),
      ),
    },
  ]);
  expect(q.entries).toEqual([]);
  expect(q.sent).toMatchObject([
    { sentId: "removed", state: SentMessage_State.REMOVED },
    { sentId: "steered", state: SentMessage_State.STEERED, turn: "1" },
  ]);
});

test("a pending start only waits for memory when the Node reports a hold", () => {
  const starting = { id: 1n, text: "held" };
  const data = toBinary(
    QueueIndexSchema,
    create(QueueIndexSchema, { starting, waitingForMemory: true }),
  );
  const q = decodeQueue([{ id: "index", data }]);
  expect(q.starting?.text).toBe("held");
  expect(q.waitingForMemory).toBe(true);
  expect(decodeQueue([index([], "ready")]).waitingForMemory).toBe(false);
});

test("mirrors translation failure and display copies without rewriting queued text", () => {
  const data = toBinary(
    QueueIndexSchema,
    create(QueueIndexSchema, {
      starting: {
        id: 3n,
        text: "你好",
        translation: { failed: true, attempt: "one", unclosedFence: true },
      },
      translation: { mine: "zh", ai: "en" },
    }),
  );
  const copy = toBinary(
    TranslationCopySchema,
    create(TranslationCopySchema, { source: "Hello", text: "你好" }),
  );
  const rows = [
    {
      id: "translations",
      data: toBinary(
        TranslationCacheSchema,
        create(TranslationCacheSchema, { slots: [{ key: "translation:1" }] }),
      ),
    },
  ];
  const queue = [{ id: "index", data }];
  expect(decodeQueue(queue, rows).translations).toEqual([]);
  const q = decodeQueue(queue, [
    ...rows,
    { id: "translation:1", data: copy },
    { id: "translation:old", data: copy },
  ]);
  expect(q.translations).toHaveLength(1);
  expect(q.starting?.text).toBe("你好");
  expect(q.starting?.translation?.failed).toBe(true);
  expect(q.starting?.translation?.unclosedFence).toBe(true);
  expect(q.translation?.ai).toBe("en");
  expect(q.translations?.[0]?.text).toBe("你好");
});

test("keeps unconfirmed delivery visible without a display cache", () => {
  const key = "translation:pending:1";
  const body = { outgoing: true, uncertain: true, entry: 1n, text: "继续" };
  const rows = [
    {
      id: "pending",
      data: toBinary(TranslationCacheSchema, create(TranslationCacheSchema, { slots: [{ key }] })),
    },
    { id: key, data: toBinary(TranslationCopySchema, create(TranslationCopySchema, body)) },
  ];
  expect(decodeQueue([index([])], rows).translations).toMatchObject([body]);
  expect(decodeQueue([index([])], rows.slice(1)).translations).toEqual([]);
});

test("assembles only contiguous reply blocks and keeps a marked original tail", () => {
  const key = "translation:in:a";
  const root = [
    {
      id: "translations",
      data: toBinary(TranslationCacheSchema, create(TranslationCacheSchema, { slots: [{ key }] })),
    },
  ];
  const block = (id: string, source: string, text: string, failed = false) => ({
    id,
    data: toBinary(
      TranslationCopySchema,
      create(TranslationCopySchema, { turn: "1", item: "x", source, text, failed }),
    ),
  });
  const first = block(key, "Hi🙂\n\n", "你好！\n\n");
  const second = block(`${key}:part:8`, "OK", "好");
  const marker = block(`${key}:part:10`, "", "", true);
  const queue = [index([])];
  expect(decodeQueue(queue, [...root, marker, first]).translations[0]?.failed).toBe(false);
  expect(decodeQueue(queue, [...root, second]).translations).toHaveLength(0);
  expect(decodeQueue(queue, [...root, marker, second, first]).translations[0]).toMatchObject({
    source: "Hi🙂\n\nOK",
    text: "你好！\n\n好",
    failed: true,
  });
});
