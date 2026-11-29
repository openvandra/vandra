import { expect, it } from "vitest";
import { relayDuration, relayLink, relayLinks, urlHost, validateRelay } from "./relays.ts";

it("counts only connections to relays still listed", () => {
  const state = (url: string, connected: boolean) => ({ url, connected });
  expect(relayLinks(undefined)).toEqual({ count: 0, connected: 0, tone: "neutral" });
  expect(
    relayLinks({ urls: ["wss://a/", "wss://b/"], states: [state("wss://old/", true)] }),
  ).toEqual({ count: 2, connected: 0, tone: "destructive" });
  expect(relayLinks({ urls: ["wss://a/", "wss://b/"], states: [state("wss://b/", true)] })).toEqual(
    { count: 2, connected: 1, tone: "success" },
  );
  expect(relayLinks({ urls: [], states: [] }, true).tone).toBe("destructive");
});

it("offers only a wss relay with a host and no credentials from a link", () => {
  expect(relayLink("wss://relay.example")).toBe("wss://relay.example/");
  expect(relayLink("wss://relay.example:7443/ws")).toBe("wss://relay.example:7443/ws");
  for (const url of [
    "",
    "junk",
    "ws://relay.example/",
    "https://relay.example/",
    "wss:///",
    "wss://user@relay.example/",
    "wss://user:secret@relay.example/",
    `wss://relay.example/${"a".repeat(120)}`,
  ])
    expect(relayLink(url)).toBeUndefined();
});

it("validates relay schemes, byte limits, and equivalent duplicates", () => {
  expect(validateRelay("ws://relay.example/", [])).toBeUndefined();
  expect(validateRelay("wss://relay.example:7443/ws", [])).toBeUndefined();
  for (const url of ["", "relay.example", "https://relay.example/", "ws:///", "ws:relay.example"])
    expect(validateRelay(url, [])).toBe("relay.invalid");
  const base = "wss://relay.example/";
  expect(validateRelay(base + "a".repeat(120 - base.length), [])).toBeUndefined();
  expect(validateRelay(base + "a".repeat(121 - base.length), [])).toBe("relay.long");
  expect(validateRelay(base + "é".repeat(60), [])).toBe("relay.long");
  expect(validateRelay("wss://RELAY.example:443", [base])).toBe("relay.duplicate");
});

it("extracts hosts for access rows and preserves the HTTPS port", () => {
  expect(urlHost("http://node.local:7878/")).toBe("node.local");
  expect(urlHost("wss://relay.example:7443/ws")).toBe("relay.example");
  expect(urlHost("https://node.example:7443/", true)).toBe("node.example:7443");
  expect(urlHost("http://[2001:db8::1]:7878/")).toBe("[2001:db8::1]");
});

it("formats compact elapsed connection durations, clamping clock skew", () => {
  const now = 10 * 86400_000;
  for (const [elapsed, value] of [
    [-1000, "0 s"],
    [0, "0 s"],
    [59000, "59 s"],
    [60000, "1 min"],
    [3599000, "59 min"],
    [7200000, "2 h"],
    [86400000, "1 d"],
  ] as const)
    expect(relayDuration(BigInt(now - elapsed), now)).toBe(value);
});
