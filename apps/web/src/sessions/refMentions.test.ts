import { parseUri, sessionUri } from "@vandra/app";
import { expect, test } from "vitest";
import { conversationTag, mentionTag, nodeOf, startTag } from "./refMentions.ts";

const network = new Uint8Array(32);
const other = new Uint8Array(32).fill(1);
const hex = "0123456789abcdef0123456789abcdef";
const session = "eirsijjge4ucskrlfqws4lzqge";

test("a conversation's mention keeps what it was called and reads back", () => {
  const uri = sessionUri(network, hex, session);
  const tag = mentionTag(
    conversationTag({
      uri,
      title: 'Fix "a|b"',
      agent: "claude",
      project: "app",
      machine: "Studio",
    }),
  );
  expect(tag?.uri?.session).toBe(session);
  expect(tag?.attrs).toEqual({
    uri,
    title: 'Fix "a|b"',
    agent: "claude",
    project: "app",
    node: "Studio",
  });
});

test("a start's mention carries session_start's arguments by the agent's uri", () => {
  const tag = mentionTag(
    startTag(network, {
      node: hex,
      agent: "codex",
      provider: "p1",
      model: "gpt-5",
      effort: "high",
      cwd: "/w/app",
      names: { provider: "Relay", project: "app", machine: "Studio" },
    }),
  );
  expect(tag?.name).toBe("start");
  expect(tag?.uri?.kind).toBe("agent");
  expect(tag?.attrs).toMatchObject({
    provider: "p1",
    model: "gpt-5",
    effort: "high",
    cwd: "/w/app",
  });
});

test("an agent's link is a mention titled by its words; a file is none", () => {
  const uri = sessionUri(network, hex, session);
  expect(mentionTag(uri, "Fix")?.attrs).toEqual({ uri, title: "Fix" });
  expect(mentionTag("src/a.ts")).toBe(undefined);
  expect(mentionTag("vandra://networks/x/nodes/y")).toBe(undefined);
  // Two tags, or a tag with text around it, is no mention.
  const one = conversationTag({ uri, title: "A", agent: "", project: "", machine: "" });
  expect(mentionTag(one + one)).toBe(undefined);
});

test("a mention is found only on its own Network's Node", () => {
  const entries = [{ node: hex, key: "k" }];
  const u = parseUri(sessionUri(network, hex, session));
  expect(nodeOf(entries, network, u)?.key).toBe("k");
  expect(nodeOf(entries, other, u)).toBe(undefined);
  expect(nodeOf(entries, undefined, u)).toBe(undefined);
});
