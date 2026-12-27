import type { Remote } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { Drafts } from "./drafts.ts";
import { forgetPairing } from "./forget-pairing.ts";
import { Outbox } from "./outbox.ts";

const device = () => {
  const kept = { text: null as string | null, refuse: false };
  return {
    kept,
    read: async () => kept.text,
    write: async (value: string) => {
      if (kept.refuse) throw new Error("Synthetic storage failure");
      kept.text = value;
    },
  };
};
async function written() {
  const messages = device();
  const words = device();
  const remote = {
    resume: () => new Promise(() => {}),
    watchPending: () => () => {},
    withdraw: () => {},
  } as unknown as Remote;
  const outbox = new Outbox(remote, messages, "device", () => {});
  await outbox.send("first", "Waiting to be sent");
  const drafts = new Drafts(words);
  drafts.keep("one/laptop/first", [{ text: "Of the first" }], new Map());
  drafts.keep("one/laptop/second", [{ text: "Of the second" }], new Map());
  await drafts.flush();
  return { messages, words, outbox, drafts };
}

test("a pairing that cannot be deleted keeps its unsent messages and drafts", async () => {
  const { messages, words, outbox, drafts } = await written();
  const store = {
    clear: async () => {
      throw new Error("Synthetic keychain failure");
    },
  };
  await expect(forgetPairing(store, outbox, drafts)).rejects.toThrow("Synthetic keychain failure");
  expect(outbox.list().map((message) => message.text)).toEqual(["Waiting to be sent"]);
  expect(JSON.parse(messages.kept.text!).length).toBe(1);
  drafts.keep("one/laptop/first", [{ text: "Written on" }], new Map());
  await drafts.flush();
  expect(words.kept.text!).toContain("Written on");
  expect(words.kept.text!).toContain("Of the second");
});

test("a pairing goes though its words cannot be deleted, and nothing shows them", async () => {
  const { messages, words, outbox, drafts } = await written();
  messages.kept.refuse = true;
  words.kept.refuse = true;
  let deleted = false;
  const store = {
    clear: async () => {
      deleted = true;
    },
  };
  await forgetPairing(store, outbox, drafts);
  expect(deleted).toBe(true);
  expect(outbox.list()).toEqual([]);
  expect(drafts.take("one/laptop/first")).toBe(undefined);
  // The next time anything is stored, they go.
  words.kept.refuse = false;
  await drafts.flush();
  expect(words.kept.text).toBe("[]");
});
