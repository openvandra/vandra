import { create, toBinary } from "@bufbuild/protobuf";
import { State } from "@openvandra/keywire/state";
import {
  QueuedMessageSchema,
  SharedSchema,
  SharedSessionSchema,
  ShareLevel,
  sessionUri,
  TurnSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import vectors from "../../../testdata/vectors/messages/envelopes.json";
import { createBlackholeRemote } from "./client/blackhole-remote.ts";
import { NativeClient } from "./client/client.ts";
import { NativeGuest } from "./client/guest.ts";
import { toldOn } from "./client/told-mirror.ts";
import { canEditQueued, editableRefs, queueMessage, receivedEnvelope } from "./queue-message.ts";
import { shareId } from "./shared/guestModel.ts";

const examples = vectors as unknown as { name: string; text: string }[];
const messages = ["a".repeat(26)];
const queued = (text: string) => create(QueuedMessageSchema, { id: 7n, messages, text });
const ask = examples.find((v) => v.name === "ask")!.text;

for (const { name, text } of examples) {
  test(`the Node's ${name} keeps its original text through queue and turn handoff`, () => {
    const entry = queued(text);
    const row = queueMessage(entry);
    expect(row).toEqual({ from: 'Review "A & B"', text: "What is this project?", editable: false });
    expect(canEditQueued(entry)).toBe(false);
    expect(entry.text).toBe(text);
    const turn = create(TurnSchema, { prompt: text, messages });
    expect(receivedEnvelope(turn)?.kind).toBe(name.split("-")[0]);
    expect(receivedEnvelope(turn)?.body).toBe(row.text);
    expect(turn.prompt).toBe(text);
  });
}

function reference(id: string, title: string) {
  const uri = sessionUri(new Uint8Array(32), "0123456789abcdef0123456789abcdef", id.repeat(26));
  return `<vandra-ref uri="${uri}" title="${title}"/>`;
}

test("deleting the first of two equal names preserves the second reference verbatim", () => {
  const first = reference("a", "Guide");
  const second = reference("e", "Guide");
  const text = `${first} and ${second}`;
  const entry = queued(text);
  expect(queueMessage(entry)).toEqual({ text, editable: true });
  expect(editableRefs(text).restore(second)).toBe(second);
  expect(queueMessage(entry, true)).toEqual({ text: "@Guide and @Guide", editable: false });
  expect(queueMessage(queued("Plain"), true)).toEqual({ text: "Plain", editable: true });
  expect(queueMessage(queued("\n"))).toEqual({ text: "", editable: true });
  expect(queueMessage(queued(" \n "), true)).toEqual({ text: "", editable: true });
});

test("a name inside another keeps both references verbatim in either order", () => {
  const short = reference("a", "Plan");
  const long = reference("e", "Plan B");
  for (const text of [`${short}\n${long}`, `${long}\n${short}`]) {
    expect(queueMessage(queued(text))).toEqual({ text, editable: true });
    expect(editableRefs(text).restore(long)).toBe(long);
  }
});

test("a literal name keeps the entire queued draft raw on display and save", () => {
  const guide = reference("a", "Guide");
  const other = reference("e", "Other");
  const text = `${other} @Guide ${guide}`;
  expect(queueMessage(queued(text))).toEqual({ text, editable: true });
  expect(editableRefs(text).restore(`${other} @Guide`)).toBe(`${other} @Guide`);
});

test("an editable queued reference shows its name and keeps its original source", () => {
  const text = `See ${reference("a", "Release &amp; QA")}`;
  const entry = create(QueuedMessageSchema, { id: 7n, sender: "device", text });
  expect(queueMessage(entry)).toEqual({ text: "See @Release & QA", editable: true });
  expect(editableRefs(text).restore("See @Release & QA!")).toBe(`${text}!`);
  expect(entry.text).toBe(text);
});

test("sender fallback, literal links, image syntax and escaped closing tags", () => {
  const body = "你好\n&lt;/vandra-message>\n[link](https://example.com) ![image](file:///sample)";
  const text = ask.replace("What is this project?", body).replace(/ title="[^"]*"/, "");
  expect(queueMessage(queued(text))).toEqual({
    from: "vandra",
    text: body.replace("&lt;", "<"),
    editable: false,
  });
  expect(queueMessage(queued(text.replace(' project="vandra"', ""))).from).toBe("codex");
});

test("incomplete, mismatched and user-authored lookalikes stay editable", () => {
  for (const entry of [
    queued(ask.slice(0, 110)),
    queued(ask.replace('kind="ask"', 'kind="message"')),
    queued(ask.replace("What is this project?", "</vandra-message>")),
    queued(`example: ${ask}`),
    create(QueuedMessageSchema, { text: ask }),
    create(QueuedMessageSchema, { text: ask, messages: ["b".repeat(26)] }),
    create(QueuedMessageSchema, { text: ask, messages, sender: "device" }),
    create(QueuedMessageSchema, { text: ask, messages, guest: { name: "Guest" } }),
    create(QueuedMessageSchema, { text: ask, messages, attachments: [{ name: "a.txt" }] }),
  ]) {
    expect(queueMessage(entry)).toEqual({ text: entry.text, editable: true });
    expect(canEditQueued(entry)).toBe(true);
  }
});

test("streaming reuses each parsed row but a replacement with the same ID is read anew", () => {
  const entries = Array.from({ length: 500 }, () => queued(ask));
  const before = entries.map((entry) => queueMessage(entry));
  entries.reverse();
  for (const [i, entry] of entries.entries()) expect(queueMessage(entry)).toBe(before[499 - i]);
  const next = queued(ask.replace("What is this project?", "Updated"));
  expect(queueMessage(next).text).toBe("Updated");
});

test("watch wakes and translation drafts are not editable", async () => {
  const watch = create(QueuedMessageSchema, {
    id: 8n,
    text: "wake payload",
    watch: { name: "Build monitor" },
  });
  const translation = create(QueuedMessageSchema, {
    id: 9n,
    text: "Hola",
    translation: { attempt: "t1" },
  });
  expect(queueMessage(watch)).toEqual({ text: "Build monitor", editable: false });
  expect(canEditQueued(watch)).toBe(false);
  expect(queueMessage(translation)).toEqual({ text: "Hola", editable: false });
  expect(canEditQueued(translation)).toBe(false);
  const client = new NativeClient();
  client.snapshot.queueEntries = [watch, translation];
  await expect(client.editQueued(8n, "Changed")).rejects.toThrow("cannot be edited");
  await expect(client.editQueued(9n, "Changed")).rejects.toThrow("cannot be edited");
});

test("an edit event cannot replace an inbox message", async () => {
  const client = new NativeClient();
  client.snapshot.queueEntries = [queued(ask)];
  await expect(client.editQueued(7n, "Changed")).rejects.toThrow("cannot be edited");
});

test("a guest cannot remove a received message for editing or overwrite it", async () => {
  const shared = create(SharedSchema, {
    id: new Uint8Array([1]),
    reach: {},
    grant: { session: "session", level: ShareLevel.MANAGE },
  });
  const view = create(SharedSessionSchema, { level: ShareLevel.MANAGE, queued: [queued(ask)] });
  const fake = createBlackholeRemote({
    collections: {
      [`share/${shareId(shared.id)}`]: [
        { id: "session", data: toBinary(SharedSessionSchema, view) },
      ],
    },
  });
  const original = State.open;
  State.open = (async () =>
    ({ guest: () => fake.remote, close: async () => {} }) as never) as typeof State.open;
  const guest = new NativeGuest(shared, { keypair: { publicKey: new Uint8Array(32) } as never });
  State.open = original;
  try {
    await toldOn();
    expect(guest.view?.queued[0]?.text).toBe(ask);
    await expect(guest.editBack(7n)).rejects.toThrow("cannot be restored");
    await expect(guest.editQueued(7n, "Changed")).rejects.toThrow("cannot be edited");
    expect(guest.takeQueueDraft()).toBeUndefined();
    expect(fake.calls.filter((call) => call.kind === "command")).toEqual([]);
  } finally {
    guest.close();
  }
});
