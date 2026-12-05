import type { Link, NetworkGraph } from "./network.ts";

// The path diagram's layout: phones and browsers, relays and machines in
// three columns, each link drawn as the path it takes: a relayed one
// through its relay's node in the middle, one between machines as an arc
// beside their column.

type NodeKind = "device" | "relay" | "machine";

export interface PlacedNode {
  id: string;
  kind: NodeKind;
  x: number;
  y: number;
}

export type EdgeStyle = "direct" | "through" | "registered";

interface PlacedEdge {
  id: string;
  d: string;
  style: EdgeStyle;
  // ends are the ids of the nodes it joins, for a node's edges to stand out.
  ends: string[];
}

export interface NetworkLayout {
  height: number;
  nodes: PlacedNode[];
  edges: PlacedEdge[];
}

// rowStep is the room each node has in its column: its tile, its name and
// a line under it.
const rowStep = 80;
const headRoom = 48;
const footRoom = 32;

const relayId = (url: string) => `relay ${url}`;

export function networkLayout(graph: NetworkGraph, width: number): NetworkLayout {
  const devices = [...graph.devices, ...graph.temporary];
  const columns: [NodeKind, string[]][] = [
    ["device", devices.map((d) => d.device.key)],
    ["relay", graph.relays.map((r) => relayId(r.url))],
    [
      "machine",
      [
        ...graph.machines.map((m) => m.key),
        ...graph.exits.map((e) => e.id),
        ...graph.lent.map((l) => l.id),
      ],
    ],
  ];
  const rows = Math.max(1, ...columns.map(([, ids]) => ids.length));
  const height = headRoom + rows * rowStep + footRoom - rowStep / 2;
  const xs = [width / 6, width / 2, (width * 5) / 6];
  const nodes: PlacedNode[] = [];
  const at = new Map<string, PlacedNode>();
  columns.forEach(([kind, ids], column) => {
    // A shorter column is centred against the longest.
    const top = headRoom + ((rows - ids.length) * rowStep) / 2;
    ids.forEach((id, i) => {
      const node = { id, kind, x: xs[column]!, y: top + i * rowStep };
      nodes.push(node);
      at.set(id, node);
    });
  });
  // A machine's arcs bulge into the room right of its column.
  const room = width - xs[2]! - 4;
  const arc = (a: PlacedNode, b: PlacedNode) => {
    const bulge = Math.min(room, 24 + Math.abs(b.y - a.y) * 0.25);
    return `M${a.x},${a.y} C${a.x + bulge},${a.y} ${b.x + bulge},${b.y} ${b.x},${b.y}`;
  };
  const line = (...points: PlacedNode[]) =>
    points.map((p, i) => `${i ? "L" : "M"}${p.x},${p.y}`).join(" ");
  const edges: PlacedEdge[] = [];
  const draw = (link: Link, i: number) => {
    const a = at.get(link.a);
    const b = at.get(link.b);
    if (!a || !b) return;
    const id = `${i} ${link.a} ${link.b}`;
    const r = link.route;
    if (r.kind === "direct") {
      edges.push({
        id,
        d: a.kind === "machine" ? arc(a, b) : line(a, b),
        style: "direct",
        ends: [a.id, b.id],
      });
      return;
    }
    const via = at.get(r.kind === "relayed" ? relayId(r.relay) : r.through);
    if (!via) {
      edges.push({
        id,
        d: a.kind === "machine" ? arc(a, b) : line(a, b),
        style: "through",
        ends: [a.id, b.id],
      });
    } else if (via.kind === "machine") {
      // Forwarded by another machine: to it, then along the machines' side.
      edges.push({
        id,
        d: `${a.kind === "machine" ? arc(a, via) : line(a, via)} ${arc(via, b).replace(/^M[^C]*/, "")}`,
        style: "through",
        ends: [a.id, via.id, b.id],
      });
    } else {
      edges.push({ id, d: line(a, via, b), style: "through", ends: [a.id, via.id, b.id] });
    }
  };
  [...graph.links, ...graph.machineLinks].forEach(draw);
  for (const relay of graph.relays)
    for (const machine of relay.registered) {
      const a = at.get(relayId(relay.url));
      const b = at.get(machine);
      if (a && b)
        edges.push({
          id: `reg ${relay.url} ${machine}`,
          d: line(a, b),
          style: "registered",
          ends: [a.id, b.id],
        });
    }
  return { height, nodes, edges };
}

export { relayId };
