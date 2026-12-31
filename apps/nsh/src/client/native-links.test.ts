import { create } from "@bufbuild/protobuf";
import { formatInvite, SessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { linkedSession, readNativeLink, replyNodeKey, replySession } from "./native-links.ts";

const uri =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4";
test("scheme and HTTPS twins select only their authoritative Network, Node and session", () => {
  const link = readNativeLink(uri);
  expect(readNativeLink(uri.replace("vandra:", "VaNdRa:"))).toEqual(link);
  expect(readNativeLink("VANDRA://relays/example.com")).toEqual({
    kind: "relay",
    relay: "wss://example.com/",
  });
  if (link.kind !== "session") throw new Error("Expected session link");
  const twin = readNativeLink(`https://node.example.test/#/${uri.slice("vandra://".length)}`);
  expect(twin).toEqual(link);
  const state = {
    phase: "paired" as const,
    connected: true,
    networkId: link.target.network,
    nodeId: "key",
    nodeResourceId: link.target.node,
    sessionsReady: false,
    sessions: [create(SessionSchema, { id: "fausukzmfuxc6mbrgiztinjwg4" })],
  };
  expect(linkedSession(link.target, state)).toBeUndefined();
  expect(linkedSession(link.target, { ...state, sessionsReady: true })).toBe(link.target.session);
  expect(() => linkedSession(link.target, { ...state, networkId: "other" })).toThrow(
    "another Network",
  );
  expect(() => linkedSession(link.target, { ...state, nodeResourceId: "other" })).toThrow(
    "another Node",
  );
  expect(() => linkedSession(link.target, { ...state, sessionsReady: true, sessions: [] })).toThrow(
    "not available",
  );
  expect(() => readNativeLink("javascript:alert(1)")).toThrow();
  expect(() => readNativeLink("x".repeat(4097))).toThrow();
});

test("only a custom scheme session can be opened from a reply", () => {
  const full = readNativeLink(uri);
  if (full.kind !== "session") throw new Error("Expected session link");
  expect(replySession(uri)).toEqual(full.target);
  const invite = formatInvite({
    network: "a".repeat(52),
    id: "a".repeat(26),
    key: `${"b".repeat(51)}a`,
    secret: "a".repeat(52),
    at: "https://node.example.test",
    open: full.target.session,
  });
  expect(readNativeLink(invite).kind).toBe("invite");
  for (const url of [
    invite,
    "vandra://app",
    "vandra://relays/example.com",
    uri.slice(0, -1),
    uri.split("/sessions")[0],
    `${uri}?more`,
    `${uri}#open=bad`,
    `https://example.test/#/${uri.slice("vandra://".length)}`,
    "javascript:alert(1)",
    "data:text/plain,example",
    "vbscript:test",
    "file:///example",
    "other://example",
  ]) {
    expect(replySession(url)).toBeUndefined();
  }
});

test("reply navigation validates the local mirror without waiting for a refresh", () => {
  const target = replySession(uri)!;
  const state = {
    phase: "paired" as const,
    connected: true,
    networkId: target.network,
    nodeId: "local",
    nodeResourceId: target.node,
    sessions: [create(SessionSchema, { id: target.session })],
    sidebarNodes: [],
    topology: [],
  };
  expect(replyNodeKey(target, state)).toBe("local");
  expect(() => replyNodeKey(target, { ...state, connected: false })).toThrow("not connected");
  expect(() => replyNodeKey(target, { ...state, sessions: [] })).toThrow("not available");
  expect(() => replyNodeKey(target, { ...state, networkId: "away" })).toThrow("another Network");
  expect(() => replyNodeKey(target, { ...state, nodeResourceId: "other" })).toThrow(
    "not available",
  );
});
