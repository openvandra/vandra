import { create } from "@bufbuild/protobuf";
import {
  ConnectionPath,
  ConnectionSchema,
  DeviceSchema,
  ExitGrantSchema,
  ExitSchema,
  ExitStatusSchema,
} from "@vandra/app";
import { expect, it } from "vitest";
import {
  deviceRoute,
  exitId,
  exitRoute,
  machineRoute,
  networkGraph,
  twinTells,
} from "./network.ts";

const [m1, m2, m3] = ["1".repeat(64), "2".repeat(64), "3".repeat(64)];
const relay = "wss://relay.example/";
const machines = [
  { key: m1, name: "studio", os: "macos", reached: true },
  { key: m2, name: "box", os: "linux", reached: false },
  { key: m3, name: "laptop", os: "windows", reached: true },
];
const app = create(DeviceSchema, { key: "a1", app: true, os: "macos", nodeKey: m1 });
const phone = create(DeviceSchema, { key: "p1", name: "iPhone", os: "ios", pairedMs: 1n });
const other = create(DeviceSchema, { key: "p2", name: "iPhone", os: "ios", pairedMs: 2n });
const peer = (key: string, path: ConnectionPath, via = "") =>
  create(ConnectionSchema, { peer: key, path, via });

it("folds a desktop app into its machine and keeps one without", () => {
  const graph = networkGraph({
    machines,
    devices: [app, phone, other],
    relays: [relay],
    connections: new Map(),
    own: "a1",
  });
  expect(graph.machines.map((m) => [m.name, m.app?.key, m.here])).toEqual([
    ["studio", "a1", true],
    ["box", undefined, false],
    ["laptop", undefined, false],
  ]);
  // The app is the machine, not a device of its own; the twins are told apart.
  expect(graph.devices.map((d) => [d.device.key, d.tell])).toEqual([
    ["p1", "key"],
    ["p2", "key"],
  ]);
});

it("tells same-named devices apart by the least that differs", () => {
  const day = 86_400_000n;
  const d = (key: string, name: string, pairedMs: bigint) => ({ key, name, pairedMs });
  const tells = twinTells([
    d("a", "iPhone", day),
    d("b", "iPhone", 3n * day),
    d("c", "Pixel", day),
    d("d", "Pixel", day + 1000n),
    d("e", "Mac", day),
  ]);
  expect(Object.fromEntries(tells)).toEqual({ a: "date", b: "date", c: "key", d: "key" });
});

it("draws the links the machines report, each pair of machines once", () => {
  const graph = networkGraph({
    machines,
    devices: [app, phone],
    relays: [relay],
    connections: new Map([
      [
        m1,
        [
          peer(m2, ConnectionPath.DIRECT),
          peer("p1", ConnectionPath.RELAYED, relay),
          // The app's own connection to its Node draws nothing.
          peer("a1", ConnectionPath.DIRECT),
          create(ConnectionSchema, { relay }),
        ],
      ],
      // m2 reports the same pair another way: m1, the lower key, has it.
      [m2, [peer(m1, ConnectionPath.RELAYED, relay), peer("p1", ConnectionPath.DIRECT)]],
      // An unknown Node's report is not drawn.
      ["9".repeat(64), [peer("p1", ConnectionPath.DIRECT)]],
    ]),
    own: "p1",
  });
  expect(graph.machineLinks).toEqual([{ a: m2, b: m1, route: { kind: "direct" } }]);
  expect(graph.links).toHaveLength(2);
  expect(graph.relays).toEqual([{ url: relay, registered: [m1] }]);
  // Not reached from here, but another machine sees it.
  expect(graph.machines[1]!.online).toBe(true);
  expect(graph.devices[0]!.online).toBe(true);
  expect(deviceRoute(graph, "p1")).toMatchObject({ kind: "mixed" });
  expect(machineRoute(graph, m1)).toMatchObject({
    kind: "route",
    route: { kind: "relayed", relay },
  });
  expect(machineRoute(graph, m3)).toEqual({ kind: "none" });
});

it("says how this device reaches a machine that reports no connections", () => {
  // An older Node publishes none: this device's own connection still tells.
  const graph = networkGraph({
    machines: [
      { ...machines[0]!, route: { kind: "direct" } },
      { ...machines[2]!, route: { kind: "relayed", relay } },
    ],
    devices: [phone],
    relays: [relay],
    connections: new Map(),
    own: "p1",
  });
  expect(machineRoute(graph, m1)).toEqual({ kind: "route", route: { kind: "direct" }, count: 1 });
  expect(machineRoute(graph, m3)).toEqual({
    kind: "route",
    route: { kind: "relayed", relay },
    count: 1,
  });
});

it("shows a borrowed Exit once, linked the way each machine last reached it", () => {
  const exit = create(ExitSchema, { id: "x1", host: { name: "Lending Mac" } });
  const gone = create(ExitSchema, { id: "x2", host: { name: "Old" }, removed: true });
  const reached = (via: string) =>
    create(ExitStatusSchema, { id: "x1", reachability: "reachable", via });
  const graph = networkGraph({
    machines,
    devices: [],
    relays: [relay],
    connections: new Map(),
    own: "p1",
    exits: new Map([
      [m1, { exits: [exit, gone], statuses: [reached("")] }],
      [m2, { exits: [exit], statuses: [create(ExitStatusSchema, { id: "x1" })] }],
      [m3, { exits: [exit], statuses: [reached(relay)] }],
    ]),
  });
  expect(graph.exits).toEqual([{ id: exitId("x1"), name: "Lending Mac", online: true }]);
  expect(exitRoute(graph, exitId("x1"))).toEqual({
    kind: "mixed",
    routes: [{ kind: "direct" }, { kind: "relayed", relay }],
  });
});

it("shows only the grants a machine lends that may still be used", () => {
  const grant = (id: number, more: object) =>
    create(ExitGrantSchema, { id: new Uint8Array([id]), expiresMs: 2000n, ...more });
  const graph = networkGraph({
    machines,
    devices: [],
    relays: [],
    connections: new Map(),
    own: "p1",
    now: 1000,
    grants: new Map([
      [
        m1,
        [
          grant(1, { label: "Alice", caller: new Uint8Array(32) }),
          grant(2, { label: "Bob", revoked: true }),
          grant(3, { label: "Carol", expiresMs: 1000n }),
          grant(4, { label: "Dan" }),
        ],
      ],
    ]),
  });
  expect(graph.lent).toEqual([
    { id: "lent 01", name: "Alice", machine: m1, redeemed: true },
    { id: "lent 04", name: "Dan", machine: m1, redeemed: false },
  ]);
});
