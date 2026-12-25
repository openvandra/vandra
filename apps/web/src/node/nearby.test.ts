import { afterEach, expect, test, vi } from "vitest";
import {
  askRelay,
  findReach,
  nearbyChoices,
  parseFound,
  parseLocal,
  probeNode,
  reachCode,
  reachesLocal,
} from "./nearby.ts";

const network = "ab".repeat(32);
const key = "cd".repeat(32);
const node = "ef".repeat(16);
const relay = "wss://relay.example/";
const listed = { network, key, node, name: "Studio", networkName: "Home", info: "" };
afterEach(() => vi.unstubAllGlobals());

test("maps keywire discovery to the page model and passes cancellation", async () => {
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json([listed]))
    .mockResolvedValueOnce(Response.json(listed));
  vi.stubGlobal("fetch", fetch);
  const controller = new AbortController();
  const answer = await askRelay(relay, controller.signal);
  expect(answer.kind === "nearby" && answer.nodes[0]).toEqual({
    network: new Uint8Array(32).fill(0xab),
    key: new Uint8Array(32).fill(0xcd),
    id: new Uint8Array(16).fill(0xef),
    relay,
    name: "Studio",
    networkName: "Home",
  });
  expect(fetch.mock.calls[0]?.[1].signal).toBe(controller.signal);
  expect((await findReach("ab2c-3d4e", relay))?.reach).toBe("AB2C3D4E");
});

test.each([429, 503])("preserves unavailable results for busy relays (%s)", async (status) => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation(() => Promise.resolve(new Response(null, { status }))),
  );
  expect(await askRelay(relay)).toEqual({ kind: "unreachable" });
  expect(await findReach("AB2C3D4E", relay)).toBeUndefined();
});

test("rejects malformed discovery and normalizes reach codes", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json([{ ...listed, key: "ab" }])));
  expect(await askRelay(relay)).toEqual({ kind: "unreachable" });
  expect(reachCode("ab2c-3d4e")).toBe("AB2C3D4E");
  expect(reachCode("AB2C3D4I")).toBeUndefined();
  expect(reachCode("AB2C\t3D4E")).toBeUndefined();
});

test("a relay that answers its host but not the lookup refuses this page", async () => {
  // The browser fails a lookup it may not read as it fails one never answered.
  const refused = vi.fn().mockRejectedValueOnce(new TypeError("Failed to fetch"));
  vi.stubGlobal("fetch", refused.mockResolvedValueOnce(new Response(null, { status: 200 })));
  expect(await askRelay(relay)).toEqual({ kind: "refused" });
  expect(refused.mock.calls[1]?.[0]).toBe("https://relay.example/healthz");
  expect(refused.mock.calls[1]?.[1].mode).toBe("no-cors");
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("Failed to fetch")));
  expect(await askRelay(relay)).toEqual({ kind: "unreachable" });
});

test("offers each Node of a Network by its own name, at its own address", () => {
  const net = new Uint8Array(32).fill(1);
  const node = (name: string, fill: number, extra = {}) => ({
    network: net,
    key: new Uint8Array(32).fill(fill),
    name,
    networkName: "Home",
    url: `ws://192.0.2.${fill}:7878/ws`,
    ...extra,
  });
  const other = node("Studio", 3, { network: new Uint8Array(32).fill(2), networkName: "Work" });
  const choices = nearbyChoices([node("Studio", 1), node("Desk", 2, { here: true }), other]);
  expect(choices.map(({ node, tag }) => [node.name, tag, node.url])).toEqual([
    ["Desk", undefined, "ws://192.0.2.2:7878/ws"],
    ["Studio", "Home", "ws://192.0.2.1:7878/ws"],
    ["Studio", "Work", "ws://192.0.2.3:7878/ws"],
  ]);
  const duplicates = nearbyChoices([node("Studio · Work", 1), node("Studio · Work", 2)]);
  expect(duplicates.map(({ node, tag }) => [node.name, tag])).toEqual([
    ["Studio · Work", "010101"],
    ["Studio · Work", "020202"],
  ]);
});

test("accepts only plain IPv4 local discoveries", () => {
  expect(
    parseFound([
      { network, key, name: "Studio", address: "192.0.2.1:7878" },
      { network, key, name: "Bad", address: "host.example:7878" },
      { network, key, name: "Bad", address: "192.0.2.1:7878/evil" },
    ]),
  ).toHaveLength(1);
  expect(parseFound(null)).toEqual([]);
});

test("knows a Node that takes a password from its listing", async () => {
  const info = Buffer.from('{"password":true}').toString("base64url");
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json([{ ...listed, info }, listed])));
  const answer = await askRelay(relay);
  expect(answer.kind === "nearby" && answer.nodes.map((n) => n.password)).toEqual([
    true,
    undefined,
  ]);
});

test("the Node of this computer is knocked on here, others from their own pages", () => {
  const node = { network: "01".repeat(32), key: "02".repeat(32), name: "Studio", password: true };
  const other = { network: "03".repeat(32), key: "04".repeat(32), name: "Desk" };
  const link = "http://10.0.0.2:7878/#/networks/x/invites/y?key=k&at=http%3A%2F%2F10.0.0.2%3A7878";
  const [here, desk, ...rest] = parseLocal({
    node,
    nearby: [
      { ...other, link },
      { ...other, link: "javascript:alert(1)" },
      { ...other, key: "zz", link },
    ],
  });
  expect(here).toMatchObject({
    url: "ws://127.0.0.1:7878/ws",
    name: "Studio",
    here: true,
    password: true,
  });
  expect(desk).toMatchObject({ name: "Desk", link });
  expect(desk).not.toHaveProperty("url");
  expect(rest).toEqual([]);
  for (const bad of [null, { node: { ...node, key: "zz" } }, { nearby: [{ ...other, link }] }])
    expect(parseLocal(bad)).toEqual([]);
});

test("Safari and iOS browsers on an https page may not ask this computer's Node", () => {
  const safari =
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15";
  const chrome =
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36";
  const iosChrome =
    "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/140.0 Mobile/15E148 Safari/604.1";
  const https = { protocol: "https:" };
  expect(reachesLocal(https, safari)).toBe(false);
  expect(reachesLocal(https, iosChrome)).toBe(false);
  expect(reachesLocal(https, chrome)).toBe(true);
  expect(reachesLocal({ protocol: "http:" }, safari)).toBe(true);
});

test.each([false, true])(
  "discovers admission providers only when shell pairing is disabled: %s",
  async (shell) => {
    vi.stubGlobal("window", shell ? { vandraShell: {} } : {});
    const providers = [{ id: "work", name: "Work" }];
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(Response.json({ vandra: "node" }))
      .mockResolvedValueOnce(Response.json(providers));
    vi.stubGlobal("fetch", fetch);
    const controller = new AbortController();
    expect(await probeNode("https://node.example.test", controller.signal)).toEqual(
      shell ? {} : { oidc: providers },
    );
    expect(fetch).toHaveBeenCalledTimes(shell ? 1 : 2);
    if (!shell) {
      expect(fetch.mock.calls[1]?.[0]).toEqual(
        new URL("https://node.example.test/auth/oidc/providers"),
      );
      expect(fetch.mock.calls[1]?.[1].signal).toBe(controller.signal);
    }
  },
);
