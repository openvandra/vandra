import { describe, expect, it } from "vitest";
import { parseRoute, type Route, routeHref } from "./route.ts";

describe("routes", () => {
  it("keeps a search term out of conversation links", () => {
    const href = routeHref({ kind: "conversation", id: "sample", find: "sensitive query" });
    expect(decodeURIComponent(href)).not.toContain("sensitive");
    expect(parseRoute(href)).toMatchObject({ find: "sensitive query" });
  });
  it("round-trip through the address", () => {
    const routes: Route[] = [
      { kind: "home" },
      { kind: "shared", id: "09".repeat(16) },
      { kind: "conversation", id: "0123abcd" },
      { kind: "conversation", id: "0123abcd", find: "a/b #1 & 中文" },
      { kind: "conversation", id: "0123abcd", find: "a/b", findItem: "turn/1#2" },
      { kind: "conversation", id: "0123abcd", subagent: "toolu_01/a/b c" },
      { kind: "project", path: "/home/me/my project#1" },
      { kind: "new" },
      { kind: "new", project: null },
      { kind: "new", project: "/w/a/b" },
      { kind: "usage" },
      { kind: "usage", all: true },
      { kind: "usage", quota: true },
      { kind: "providers" },
      { kind: "providers", selection: { id: "provider/id #1" } },
      { kind: "providers", selection: { preset: "deepseek" } },
      { kind: "providers", selection: { preset: "endpoint" } },
      { kind: "providers", selection: { own: true } },
      { kind: "devices" },
      { kind: "devices", page: "temporary" },
      { kind: "devices", page: "pair" },
      { kind: "devices", page: "https" },
      { kind: "devices", page: "lan" },
      { kind: "relays" },
      { kind: "relays", add: "wss://relay.example/a" },
      { kind: "open", link: "vandra://networks/x/invites/y#key=a&b" },
      { kind: "search", text: "" },
      { kind: "search", text: "部署 to/a#b" },
    ];
    for (const r of routes) expect(parseRoute(routeHref(r))).toEqual(r);
  });

  it("opens the Network page at its stable address", () => {
    expect(routeHref({ kind: "devices" })).toBe("#/devices");
    expect(parseRoute("#/devices")).toEqual({ kind: "devices" });
  });

  it("opens settings and its categories at distinct addresses", () => {
    expect(routeHref({ kind: "settings" })).toBe("#/settings");
    expect(parseRoute("#/settings")).toEqual({ kind: "settings" });
    for (const page of ["voice", "speech-recognition", "agent-sessions", "updates"] as const) {
      expect(routeHref({ kind: "settings", page })).toBe(`#/settings/${page}`);
      expect(parseRoute(`#/settings/${page}`)).toEqual({ kind: "settings", page });
    }
    expect(parseRoute("#/settings/unknown")).toEqual({ kind: "settings" });
  });

  it("opens the Network sub-pages and rejects unknown ones", () => {
    for (const page of ["pair", "https", "lan"] as const) {
      expect(routeHref({ kind: "devices", page })).toBe(`#/devices/${page}`);
      expect(parseRoute(`#/devices/${page}`)).toEqual({ kind: "devices", page });
    }
    expect(parseRoute("#/devices/unknown")).toEqual({ kind: "home" });
    expect(parseRoute("#/devices/pair/extra")).toEqual({ kind: "home" });
    expect(parseRoute("#/devices/relay")).toEqual({ kind: "home" });
  });

  it("leave unknown addresses home", () => {
    expect(parseRoute("#pair=00")).toEqual({ kind: "home" });
    expect(parseRoute("")).toEqual({ kind: "home" });
    expect(parseRoute("#/c/")).toEqual({ kind: "home" });
  });
});

it("addresses sessions, projects and new conversations on a Node", () => {
  for (const route of [
    { kind: "conversation", id: "same/id" },
    { kind: "project", path: "/work/project #1" },
    { kind: "new" },
    { kind: "new", project: "/work/project" },
    { kind: "new", project: null },
    { kind: "providers" },
    { kind: "devices", page: "pair" },
    { kind: "devices", page: "https" },
    { kind: "devices", page: "lan" },
    { kind: "providers", selection: { id: "provider/id #1" } },
    { kind: "providers", selection: { preset: "openai" } },
    { kind: "providers", selection: { preset: "endpoint" } },
  ] as Route[]) {
    const node = "abcdef012345";
    expect(parseRoute(routeHref({ ...route, node }))).toEqual({ ...route, node });
    expect(routeHref({ ...route, node }, node)).toBe(routeHref(route));
  }
});

it("rejects malformed routes without throwing or selecting another Node", () => {
  expect(parseRoute("#/n/not-a-key/c/id")).toEqual({ kind: "home" });
  expect(parseRoute("#/n/abcdef012345/c/%invalid")).toEqual({ kind: "home" });
  expect(parseRoute("#/c/%invalid")).toEqual({ kind: "home" });
});

it("resolves a unique Node prefix and refuses missing or ambiguous prefixes", async () => {
  const { resolveNode } = await import("./route.ts");
  const a = `abcdef012345${"01".repeat(26)}`;
  const b = `123456abcdef${"02".repeat(26)}`;
  expect(resolveNode(undefined, [a, b], a)).toBe(a);
  expect(resolveNode(b.slice(0, 12), [a, b], a)).toBe(b);
  expect(resolveNode("000000000000", [a, b], a)).toBeUndefined();
  expect(resolveNode(a.slice(0, 12), [a, a.slice(0, 12) + "ff".repeat(26)], a)).toBeUndefined();
});

it("distinguishes the Node default from an explicit No project choice", () => {
  expect(routeHref({ kind: "new" })).toBe("#/new");
  expect(parseRoute("#/new")).toEqual({ kind: "new" });
  expect(routeHref({ kind: "new", project: null })).toBe("#/new/none");
  expect(parseRoute("#/new/none")).toEqual({ kind: "new", project: null });
});

it("addresses provider details and new preset forms without losing Node scope", () => {
  expect(parseRoute("#/providers/relay")).toEqual({
    kind: "providers",
    selection: { id: "relay" },
  });
  expect(parseRoute("#/providers/new/openrouter")).toEqual({
    kind: "providers",
    selection: { preset: "openrouter" },
  });
  expect(
    routeHref({ kind: "providers", selection: { preset: "endpoint" }, node: "abcdef012345" }),
  ).toBe("#/n/abcdef012345/providers/new/endpoint");
  expect(parseRoute("#/providers/new/")).toEqual({ kind: "home" });
  expect(parseRoute("#/providers/new/openai/extra")).toEqual({ kind: "home" });
  expect(parseRoute("#/providers/%invalid")).toEqual({ kind: "home" });
});

it("keeps shared conversations outside the Node namespace and rejects malformed IDs", () => {
  expect(parseRoute("#/shared/invalid")).toEqual({ kind: "home" });
  expect(parseRoute(`#/n/${"a".repeat(12)}/shared/${"09".repeat(16)}`)).toEqual({ kind: "home" });
});
it("addresses Network sharing independently of the selected Node", () => {
  for (const route of [
    { kind: "sharing" },
    { kind: "sharing", person: "a1b2" },
    { kind: "sharing", person: "share:ab:cd" },
    { kind: "sharing", view: "with-me" },
    { kind: "sharing", view: "activity" },
  ] as const)
    expect(parseRoute(routeHref(route))).toEqual(route);
  expect(routeHref({ kind: "sharing", node: "abcdef012345" })).toBe("#/sharing");
});

it("opens another Node's usage", () => {
  const node = "abcdef012345".padEnd(64, "0");
  expect(routeHref({ kind: "usage", node }, "f".repeat(64))).toBe("#/n/abcdef012345/usage");
  expect(parseRoute("#/n/abcdef012345/usage")).toEqual({ kind: "usage", node: "abcdef012345" });
});

it("keeps the Network's relays outside the Node namespace", () => {
  expect(routeHref({ kind: "relays", node: "abcdef012345" })).toBe("#/relays");
  expect(parseRoute("#/n/abcdef012345/relays")).toEqual({ kind: "home" });
});

it("follows a link's twin: a relay to the relays page, any other to open", () => {
  expect(parseRoute("#/relays/relay.example:8443/n")).toEqual({
    kind: "relays",
    add: "wss://relay.example:8443/n",
  });
  expect(parseRoute("#/networks/x/invites/y?key=k")).toEqual({
    kind: "open",
    link: "vandra://networks/x/invites/y#key=k",
  });
  // A word no page begins is a link of a kind a newer Vandra may know.
  expect(parseRoute("#/planets/x")).toEqual({ kind: "open", link: "vandra://planets/x" });
  expect(parseRoute("#/relays/Bad")).toEqual({ kind: "open", link: "vandra://relays/Bad" });
  expect(parseRoute("#/open/https%3A%2F%2Fx")).toEqual({ kind: "home" });
  // A twin the phone apps scanned, or were given, as they hand it on.
  expect(
    parseRoute(`#/open/${encodeURIComponent("http://10.0.0.2:7878/#/networks/x/invites/y?key=k")}`),
  ).toEqual({ kind: "open", link: "vandra://networks/x/invites/y#key=k" });
  expect(
    parseRoute(`#/open/${encodeURIComponent("https://p.example/#/open/https%3A%2F%2Fq")}`),
  ).toEqual({
    kind: "home",
  });
});
