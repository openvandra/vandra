import { type Connection, ConnectionPath, type Device } from "@vandra/app";
import { deviceKind } from "./devices.ts";

// The Network as its Nodes say it is connected: its machines, the phones
// and browsers paired with it, its relays, and the links between them,
// each the path its connection takes now. Every link is one a Node
// reported, or this device's own connection to a machine as this device
// holds it, which no Node before connections were published reports.

interface NetworkMachine {
  key: string;
  name: string;
  os?: string | undefined;
  // reached says this device is connected to it now.
  reached: boolean;
  // route is the path this device's own connection to it takes now.
  route?: Route | undefined;
}

export interface NetworkInput {
  machines: NetworkMachine[];
  // devices are those paired, as the entry Node lists them.
  devices: Device[];
  // relays are the Network's relays' URLs.
  relays: string[];
  // connections are each Node's, by its key, of those that told them.
  connections: ReadonlyMap<string, readonly Connection[]>;
  // own is this device's key.
  own: string;
}

// A Route is the path one connection takes.
export type Route =
  | { kind: "direct" }
  | { kind: "relayed"; relay: string }
  | { kind: "forwarded"; through: string };

// A Link is a connection a machine reported: from a device or another
// machine, a, to the machine b.
export interface Link {
  a: string;
  b: string;
  route: Route;
}

interface MachineNode {
  key: string;
  name: string;
  os?: string | undefined;
  online: boolean;
  here: boolean;
  // app is its desktop app, if it has one paired.
  app?: Device | undefined;
}

interface DeviceNode {
  device: Device;
  online: boolean;
  here: boolean;
  // tell, when another device goes by the same name, is what tells it
  // apart: the day it was paired, else the minute too, else its key.
  tell?: Tell | undefined;
}

export interface RelayNode {
  url: string;
  // registered are the machines registered at it now.
  registered: string[];
}

export interface NetworkGraph {
  machines: MachineNode[];
  // devices are the phones and browsers paired for good, temporary those
  // let in for a while.
  devices: DeviceNode[];
  temporary: DeviceNode[];
  relays: RelayNode[];
  // links run from a device to a machine; machineLinks between two
  // machines, once for each pair.
  links: Link[];
  machineLinks: Link[];
  // here is what this device is in the graph: a device's key, or the
  // machine whose desktop app it is.
  here: string;
}

const sameUrl = (a: string, b: string) => {
  try {
    return new URL(a).href === new URL(b).href;
  } catch {
    return a === b;
  }
};

function routeOf(c: Connection): Route | undefined {
  switch (c.path) {
    case ConnectionPath.DIRECT:
      return { kind: "direct" };
    case ConnectionPath.RELAYED:
      return { kind: "relayed", relay: c.via };
    case ConnectionPath.FORWARDED:
      return { kind: "forwarded", through: c.via };
    default:
      return undefined;
  }
}

export function networkGraph(input: NetworkInput): NetworkGraph {
  const machineKeys = new Set(input.machines.map((m) => m.key));
  const apps = new Map<string, Device>();
  const appKeys = new Set<string>();
  for (const d of input.devices) {
    if (!d.app) continue;
    appKeys.add(d.key);
    if (d.nodeKey && machineKeys.has(d.nodeKey)) apps.set(d.nodeKey, d);
  }
  const ownApp = input.devices.find((d) => d.app && d.key === input.own);
  const here = ownApp?.nodeKey || input.own;

  const seen = new Set<string>();
  const links: Link[] = [];
  // Each pair of machines once: as the one with the lower key reports it,
  // or the other if it alone does.
  const pairs = new Map<string, { link: Link; byLower: boolean }>();
  const registrations = new Map<string, Set<string>>();
  for (const [node, rows] of input.connections) {
    if (!machineKeys.has(node)) continue;
    for (const c of rows) {
      if (c.relay) {
        const relay = input.relays.find((url) => sameUrl(url, c.relay)) ?? c.relay;
        if (!registrations.has(relay)) registrations.set(relay, new Set());
        registrations.get(relay)!.add(node);
        continue;
      }
      const route = routeOf(c);
      if (!route || c.peer === node || appKeys.has(c.peer)) continue;
      seen.add(c.peer);
      if (machineKeys.has(c.peer)) {
        const [lower, upper] = node < c.peer ? [node, c.peer] : [c.peer, node];
        const pair = `${lower} ${upper}`;
        const byLower = node === lower;
        if (!pairs.has(pair) || (byLower && !pairs.get(pair)!.byLower))
          pairs.set(pair, { link: { a: c.peer, b: node, route }, byLower });
      } else {
        links.push({ a: c.peer, b: node, route });
      }
    }
  }

  // This device's own connections are what it holds: they stand for the
  // link between it and each machine, whatever a machine reported.
  for (const m of input.machines) {
    if (!m.reached || !m.route || m.key === here) continue;
    if (machineKeys.has(here)) {
      const [lower, upper] = here < m.key ? [here, m.key] : [m.key, here];
      pairs.set(`${lower} ${upper}`, {
        link: { a: here, b: m.key, route: m.route },
        byLower: true,
      });
    } else {
      const at = links.findIndex((l) => l.a === here && l.b === m.key);
      if (at >= 0) links.splice(at, 1);
      links.push({ a: here, b: m.key, route: m.route });
    }
  }

  const people = input.devices.filter((d) => !d.app);
  const tells = twinTells(people);
  const deviceNode = (d: Device): DeviceNode => ({
    device: d,
    online: d.online || seen.has(d.key),
    here: d.key === input.own,
    tell: tells.get(d.key),
  });
  const relays = [
    ...input.relays,
    ...[...registrations.keys()].filter((r) => !input.relays.includes(r)),
  ];
  return {
    machines: input.machines.map((m) => ({
      key: m.key,
      name: m.name,
      os: m.os,
      online: m.reached || seen.has(m.key),
      here: m.key === here,
      app: apps.get(m.key),
    })),
    devices: people.filter((d) => !d.temporary).map(deviceNode),
    temporary: people.filter((d) => d.temporary).map(deviceNode),
    relays: relays.map((url) => ({ url, registered: [...(registrations.get(url) ?? [])] })),
    links,
    machineLinks: [...pairs.values()].map((p) => p.link),
    here,
  };
}

export type Tell = "date" | "time" | "key";

const day = (ms: bigint) => new Date(Number(ms)).toDateString();
const minute = (ms: bigint) => Math.floor(Number(ms) / 60_000);

// twinTells is, for each device that shares its name, the least that tells
// it apart from the others of that name.
export function twinTells(devices: Pick<Device, "key" | "name" | "pairedMs">[]): Map<string, Tell> {
  const byName = new Map<string, Pick<Device, "key" | "name" | "pairedMs">[]>();
  for (const d of devices) byName.set(d.name, [...(byName.get(d.name) ?? []), d]);
  const tells = new Map<string, Tell>();
  for (const group of byName.values()) {
    if (group.length < 2) continue;
    const distinct = (f: (ms: bigint) => string | number) =>
      new Set(group.map((d) => f(d.pairedMs))).size === group.length;
    const tell: Tell = distinct(day) ? "date" : distinct(minute) ? "time" : "key";
    for (const d of group) tells.set(d.key, tell);
  }
  return tells;
}

// linksOf are the links that end at or start from key.
const linksOf = (graph: NetworkGraph, key: string): Link[] =>
  [...graph.links, ...graph.machineLinks].filter((l) => l.a === key || l.b === key);

// A RouteLabel says how something connects, in a form a page words: as
// one route, or several.
export type RouteLabel =
  | { kind: "here" }
  | { kind: "none" }
  | { kind: "route"; route: Route; count: number }
  | { kind: "mixed"; routes: Route[] }
  | { kind: "relay"; machines: number };

const routeKey = (r: Route) =>
  r.kind === "direct" ? "direct" : r.kind === "relayed" ? `relay ${r.relay}` : `via ${r.through}`;

function summarize(links: Link[]): RouteLabel {
  const routes = new Map<string, Route>();
  for (const l of links) routes.set(routeKey(l.route), l.route);
  if (routes.size === 0) return { kind: "none" };
  if (routes.size === 1) return { kind: "route", route: links[0]!.route, count: links.length };
  return { kind: "mixed", routes: [...routes.values()] };
}

// deviceRoute is how a device connects to the machines: the route of its
// links, if one, else each.
export const deviceRoute = (graph: NetworkGraph, key: string): RouteLabel =>
  summarize(graph.links.filter((l) => l.a === key));

// machineRoute is how this device and the machine are connected, as the
// machine reports it.
export function machineRoute(graph: NetworkGraph, key: string): RouteLabel {
  if (key === graph.here) return { kind: "here" };
  return summarize(linksOf(graph, key).filter((l) => l.a === graph.here || l.b === graph.here));
}

export const relayRoute = (relay: RelayNode): RouteLabel => ({
  kind: "relay",
  machines: relay.registered.length,
});

// appKind names a desktop app by the system it runs on: its own, else
// its machine's, as an app paired before devices told theirs says none.
export function appKind(
  app: Device | undefined,
  machineOs?: string | undefined,
): "mac" | "windows" | "linux" | "other" | "none" {
  if (!app) return "none";
  const os = app.os || machineOs;
  return os === "macos" ? "mac" : os === "windows" || os === "linux" ? os : "other";
}

// networkTone is the Network's mark: the machines this device reaches and
// the relays its entry Node is registered at.
export function networkTone(
  machines: { reached: boolean }[],
  relays: "success" | "destructive" | "neutral",
): "success" | "warning" | "destructive" | "neutral" {
  if (relays === "destructive") return "destructive";
  const reached = machines.filter((m) => m.reached).length;
  if (reached === 0) return machines.length ? "destructive" : "neutral";
  return reached < machines.length ? "warning" : "success";
}

// isPhone says a device is a phone rather than a browser elsewhere.
export const isPhone = (d: Device) => deviceKind(d) === "phone";
