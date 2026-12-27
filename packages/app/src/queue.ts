import { fromBinary } from "@bufbuild/protobuf";
import type { Row } from "@openvandra/keywire/state";
import {
  type FlowStep,
  type QueuedMessage,
  QueuedMessageSchema,
  QueueIndexSchema,
  type SentMessage,
  TranslationCacheSchema,
  type TranslationCopy,
  TranslationCopySchema,
  type TranslationSettings,
} from "./gen/vandra/app/v1/app_pb.ts";

// queueCollection holds a session's queue: its entries, by id, and their
// order in the row "index".
export const queueCollection = (session: string) => `queue/${session}`;
export const translationsCollection = (session: string) => `translations/${session}`;

// SessionQueue is what a session was sent and has not handed to its agent:
// the queue in order, and the entry about to start.
export interface SessionQueue {
  translation: TranslationSettings | undefined;
  translations: TranslationCopy[];
  entries: QueuedMessage[];
  starting: QueuedMessage | undefined;
  waitingForMemory: boolean;
  waitingForSlot: boolean;
  // steering are the messages waiting to be handed to the running turn.
  steering: QueuedMessage[];
  sent: SentMessage[];
  // waitingForEarlierWork says the queue waits for work the session's
  // process, left by an earlier Node, carries to end.
  waitingForEarlierWork: boolean;
  flow: FlowStep[];
}

export const emptyQueue: SessionQueue = {
  translation: undefined,
  translations: [],
  entries: [],
  starting: undefined,
  waitingForMemory: false,
  waitingForSlot: false,
  steering: [],
  sent: [],
  waitingForEarlierWork: false,
  flow: [],
};

// decodeQueue reads a session's queue from its collection's rows. An entry
// the index names but the rows lack yet is left out.
export function decodeQueue(
  rows: readonly Pick<Row, "id" | "data">[],
  translationRows: readonly Pick<Row, "id" | "data">[] = [],
): SessionQueue {
  const index = rows.find((r) => r.id === "index");
  if (!index) return emptyQueue;
  const order = fromBinary(QueueIndexSchema, index.data);
  const byId = new Map<bigint, QueuedMessage>();
  for (const r of rows) {
    if (r.id !== "index") {
      const m = fromBinary(QueuedMessageSchema, r.data);
      byId.set(m.id, m);
    }
  }
  const copies = new Map<string, TranslationCopy>();
  const keys: string[] = [];
  for (const row of translationRows) {
    if (row.id === "translations" || row.id === "pending") {
      for (const slot of fromBinary(TranslationCacheSchema, row.data).slots) keys.push(slot.key);
    } else if (row.id.startsWith("translation:")) {
      copies.set(row.id, fromBinary(TranslationCopySchema, row.data));
    }
  }
  // Only complete prefixes are visible. Mirror rows may arrive out of
  // order and offsets count UTF-8 bytes, not JavaScript code units.
  const translations: TranslationCopy[] = [];
  const encoder = new TextEncoder();
  for (const key of keys) {
    const root = copies.get(key);
    if (!root) continue;
    translations.push(root);
    if (root.outgoing || !root.source) continue;
    let at = encoder.encode(root.source).length;
    for (;;) {
      const part = copies.get(`${key}:part:${at}`);
      if (!part) break;
      root.failed ||= part.failed;
      if (!part.source) break;
      root.source += part.source;
      root.text += part.text;
      at += encoder.encode(part.source).length;
    }
  }
  return {
    translation: order.translation,
    translations,
    entries: order.order.flatMap((id) => byId.get(id) ?? []),
    starting: order.starting,
    waitingForMemory: order.waitingForMemory,
    waitingForSlot: order.waitingForSlot,
    steering: order.steering,
    sent: order.sent,
    waitingForEarlierWork: order.waitingForEarlierWork,
    flow: order.flow,
  };
}
