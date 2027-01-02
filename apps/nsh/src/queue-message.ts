import { parseRefs, type QueuedMessage, type Turn } from "@vandra/app";
import { type MessageEnvelope, messageEnvelope } from "./shared/messageEnvelope.ts";
import { queuedRefs } from "./shared/queuedRefs.ts";

type Delivery = QueuedMessage | Turn;
const received = new WeakMap<Delivery, MessageEnvelope | null>();

// Only the Node can put a message in the inbox. A pasted envelope is still
// the user's draft. A retry may carry earlier inbox IDs alongside this one.
export function receivedEnvelope(entry: Delivery | undefined) {
  if (!entry || entry.sender || entry.guest || entry.attachments.length || !entry.messages.length)
    return;
  const cached = received.get(entry);
  if (cached !== undefined) return cached ?? undefined;
  const text = "prompt" in entry ? entry.prompt : entry.text;
  const envelope = messageEnvelope(text);
  if (envelope) {
    const header = text.slice(0, text.indexOf("\n"));
    if (entry.messages.some((id) => header.includes(` id="${envelope.from.uri}/messages/${id}"`))) {
      received.set(entry, envelope);
      return envelope;
    }
  }
  received.set(entry, null);
}

export const canEditQueued = (entry: QueuedMessage) =>
  !entry.command && !entry.watch && !entry.translation && !receivedEnvelope(entry);

// An edited row finds its mentions by name. When one name could be read
// inside another, or in the words around it, deleting one may hand its
// place to the wrong mention: keep the whole draft literal through save.
export function editableRefs(text: string) {
  const parts = parseRefs(text);
  const names = parts.filter((p) => p.tag).map((p) => queuedRefs(p.source).shown);
  const words = parts.filter((p) => !p.tag).map((p) => p.source);
  const unclear = names.some(
    (name, i) =>
      words.some((w) => w.includes(name)) || names.some((n, j) => i !== j && n.includes(name)),
  );
  return unclear ? { shown: text, restore: (edited: string) => edited } : queuedRefs(text);
}

type Row = { text: string; editable: boolean; from?: string };
const rows = new WeakMap<QueuedMessage, Row>();
const guestRows = new WeakMap<QueuedMessage, Row>();

// Protobuf rows are replaced when the mirror changes. Streaming updates
// keep the same rows, including those that failed envelope validation.
export function queueMessage(entry: QueuedMessage, guest = false): Row {
  const cache = guest ? guestRows : rows;
  const cached = cache.get(entry);
  if (cached) return cached;
  const envelope = receivedEnvelope(entry);
  let row: Row;
  if (entry.command) row = { text: "Compact conversation", editable: false };
  else if (entry.watch) row = { text: entry.watch.name, editable: false };
  else if (envelope) {
    const { title, project, agent } = envelope.from;
    row = {
      from: title?.trim() || project?.trim() || agent?.trim() || "Session",
      text: queuedRefs(envelope.body).shown,
      editable: false,
    };
  } else if (entry.translation) {
    row = { text: editableRefs(entry.text).shown, editable: false };
  } else if (entry.text.trim() === "") {
    row = { text: "", editable: true };
  } else if (guest) {
    const text = queuedRefs(entry.text).shown;
    row = { text, editable: text === entry.text };
  } else row = { text: editableRefs(entry.text).shown, editable: true };
  cache.set(entry, row);
  return row;
}
