import { expect, test } from "vitest";
import {
  conversationItems,
  latestLimit,
  type MentionConversation,
  matchLimit,
} from "./conversationSuggestions.ts";

const conversation = (n: number, more: Partial<MentionConversation> = {}): MentionConversation => ({
  id: `node:${n}`,
  uri: `vandra://networks/n/nodes/node/sessions/${n}`,
  title: `Conversation ${n}`,
  agent: "agent",
  project: "",
  machine: "Desk",
  active: n * 1000,
  ...more,
});

test("offers the latest few, most recent first, but the one being written in", () => {
  const all = Array.from({ length: 10 }, (_, i) => conversation(i + 1));
  const items = conversationItems(all, "", "node:10");
  expect(items.map((i) => i.label)).toEqual([9, 8, 7, 6, 5].map((n) => `Conversation ${n}`));
  expect(items).toHaveLength(latestLimit);
  expect(items[0]!.id).toBe(
    '<vandra-ref uri="vandra://networks/n/nodes/node/sessions/9" title="Conversation 9" agent="agent" node="Desk"/>',
  );
});

test("finds by title, project or machine, marking the title, up to a limit", () => {
  const items = conversationItems(
    [
      conversation(1, { title: "Ship the Relay" }),
      conversation(2, { project: "relay-server" }),
      conversation(3, { machine: "Relay box" }),
      conversation(4),
    ],
    "relay",
  );
  expect(items.map((i) => i.label)).toEqual(["Conversation 3", "Conversation 2", "Ship the Relay"]);
  expect(items.map((i) => i.highlight)).toEqual([[], [], [9, 10, 11, 12, 13]]);
  const many = Array.from({ length: 20 }, (_, i) => conversation(i + 1));
  expect(conversationItems(many, "conv")).toHaveLength(matchLimit);
});

test("says where a conversation is, its project first if it has one", () => {
  const [inProject, inNone] = conversationItems(
    [conversation(2, { project: "vandra" }), conversation(1)],
    "",
  );
  expect(inProject!.description).toBe("vandra · Desk");
  expect(inNone!.description).toBe("Desk");
});
