import { expect, it } from "vitest";
import {
  blocked,
  meaning,
  onLocalNetwork,
  readAddress,
  socketOf,
  startAddress,
} from "./address.ts";
import { readProbe } from "./nearby.ts";

it("adds a scheme and, without a port, a Node's port to a bare address", () => {
  const chain = (typed: string) => {
    const pages: string[] = [];
    for (let a = readAddress(typed); a; a = a.next) pages.push(a.page);
    return pages;
  };
  // A name: https, plain HTTP, then a Node's port as a Node serves it.
  expect(chain(" vandra.example.com ")).toEqual([
    "https://vandra.example.com/",
    "http://vandra.example.com/",
    "http://vandra.example.com:7878/",
  ]);
  expect(readAddress("vandra.example.com")?.relay).toBe("wss://vandra.example.com/");
  // An IP address or a .local name: plain HTTP alone.
  // A bare local address is a Node's before whatever else serves its
  // default port, which would answer as a relay refusing the page.
  expect(chain("192.168.1.10")).toEqual(["http://192.168.1.10:7878/", "http://192.168.1.10/"]);
  expect(chain("192.168.1.10:7000")).toEqual(["http://192.168.1.10:7000/"]);
  expect(chain("studio.local:7878")).toEqual(["http://studio.local:7878/"]);
  expect(chain("[fe80::1]")).toEqual(["http://[fe80::1]:7878/", "http://[fe80::1]/"]);
  // A name with a port: both schemes, there.
  expect(chain("desk:7878")).toEqual(["https://desk:7878/", "http://desk:7878/"]);
  // A URL is taken as it is; a relay's keeps its path.
  expect(chain("https://vandra.example.com")).toEqual(["https://vandra.example.com/"]);
  expect(readAddress("wss://relay.example.com/r")).toMatchObject({
    page: "https://relay.example.com/",
    relay: "wss://relay.example.com/r",
  });
  for (const bad of ["", "ftp://x.example", "https://user:pw@x.example", "x.example/?a=1", "a b"])
    expect(readAddress(bad)).toBeUndefined();
});

it("starts from the page's own origin, but on the official web app", () => {
  expect(startAddress("http://192.168.1.10:7878", "https://app.vandra.live")).toBe(
    "http://192.168.1.10:7878",
  );
  expect(startAddress("https://app.vandra.live", "https://app.vandra.live")).toBe("");
});

it("knows an https page cannot ask a plain http address but this computer's", () => {
  const lan = readAddress("192.168.1.10:7878")!;
  const here = readAddress("127.0.0.1:7878")!;
  expect(blocked("https:", lan, true)).toBe(true);
  expect(blocked("http:", lan, true)).toBe(false);
  expect(blocked("https:", here, true)).toBe(false);
  expect(blocked("https:", here, false)).toBe(true);
  expect(blocked("https:", readAddress("vandra.example.com")!, false)).toBe(false);
});

it("takes a relay's listing first, then a Node's word, before an opaque answer", () => {
  const nearby = { kind: "nearby" as const, nodes: [] };
  expect(meaning(nearby, {})).toBe("relay");
  // Any web server answers opaquely, a Node's too: it is the Node.
  expect(meaning({ kind: "refused" }, {})).toBe("node");
  expect(meaning({ kind: "refused" }, undefined)).toBe("refused");
  expect(meaning({ kind: "unreachable" }, undefined)).toBe("none");
  expect(readProbe({ vandra: "relay" })).toBeUndefined();
  expect(readProbe({ vandra: "node" })).toEqual({});
  expect(
    readProbe({
      vandra: "node",
      node: { network: "ab".repeat(32), key: "cd".repeat(32), name: "studio", password: true },
    })?.node,
  ).toMatchObject({ name: "studio", password: true });
});

it("dials directly only a computer on the local network", () => {
  for (const host of [
    "192.168.1.10:7878",
    "10.0.0.2",
    "172.20.0.3",
    "169.254.1.1",
    "studio.local",
    "[fd00::20]",
    "[fe80::1]:7878",
  ])
    expect(onLocalNetwork(`http://${host}/`), host).toBe(true);
  for (const host of [
    "8.8.8.8",
    "172.32.0.1",
    "127.0.0.1:7878",
    "localhost",
    "desk:7878",
    "node.example.com",
    "[2001:db8::1]",
  ])
    expect(onLocalNetwork(`http://${host}/`), host).toBe(false);
  expect(socketOf("http://192.168.1.10:7878/")).toBe("ws://192.168.1.10:7878/ws");
});
