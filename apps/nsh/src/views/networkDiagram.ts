import { isPhone, type NetworkGraph } from "../../../web/src/sessions/network.ts";
import {
  type EdgeStyle,
  networkLayout,
  type PlacedNode,
  relayId,
} from "../../../web/src/sessions/networkLayout.ts";

type Label = {
  name: string;
  hint?: string | undefined;
  os?: string | undefined;
  fallback?: "SmartPhone01" | "Browser";
};

// Use the web roster's pairing date/minute. When it would use key material,
// or a date would be truncated, use the pairing order within that name.
export function labels(graph: NetworkGraph, compact: boolean) {
  const names = new Map<string, Label>();
  const order = new Map<string, number>();
  const devices = [...graph.devices, ...graph.temporary].sort(
    (a, b) =>
      Number(a.device.pairedMs - b.device.pairedMs) || a.device.key.localeCompare(b.device.key),
  );
  for (const { device, tell } of devices) {
    const { key, name, pairedMs } = device;
    let hint: string | undefined;
    if (tell) {
      const index = (order.get(name) ?? 0) + 1;
      order.set(name, index);
      const date = new Date(Number(pairedMs));
      const two = (n: number) => String(n).padStart(2, "0");
      const day = `${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())}`;
      hint =
        compact || tell === "key" || !Number.isFinite(date.getTime())
          ? `#${index}`
          : tell === "date"
            ? day
            : `${day.slice(2)} ${two(date.getHours())}:${two(date.getMinutes())}`;
    }
    names.set(key, {
      name: name || key.slice(0, 12),
      hint,
      os: device.os,
      fallback: isPhone(device) ? "SmartPhone01" : "Browser",
    });
  }
  for (const r of graph.relays) {
    let name = "—";
    try {
      name = new URL(r.url).host || name;
    } catch {
      // An invalid URL may still contain credentials or query parameters.
    }
    names.set(relayId(r.url), { name });
  }
  for (const m of graph.machines) names.set(m.key, { name: m.name, os: m.os });
  for (const e of [...graph.exits, ...graph.lent]) names.set(e.id, { name: e.name });
  return names;
}

type Point = [number, number];
type Tile = Pick<PlacedNode, "id" | "kind"> & {
  left: number;
  top: number;
  width: number;
  height: number;
};
export type Segment = {
  id: string;
  from: string;
  to: string;
  style: EdgeStyle;
  points: Point[];
  left: number;
  top: number;
  width: number;
  height: number;
};
type Route = { id: string; style: EdgeStyle; ends: string[]; hops: string[] };
export type Diagram = {
  roster: string;
  signature: string;
  tiles: Tile[];
  idle: string[];
  routes: Route[];
  segments: Segment[];
  height: number;
};

// Anchor on the machines. Place each column near the mean row of its
// neighbours on the right, leaving enough rows for the nodes still to come.
function place(
  nodes: PlacedNode[],
  neighbours: Map<string, Set<string>>,
  width: number,
  scale: number,
) {
  const columns = (["machine", "relay", "device"] as const).map((kind) =>
    nodes.filter((n) => n.kind === kind && (kind !== "device" || neighbours.has(n.id))),
  );
  const rows = Math.max(...columns.map((c) => c.length));
  const gutter = Math.min(80, Math.round(width * 0.09));
  const tileWidth = Math.min(208, Math.floor(width * 0.24));
  const tileHeight = Math.ceil(16 * scale) * 2 + 12;
  const step = tileHeight + 32;
  const tiles: Tile[] = [];
  const row = new Map<string, number>();
  for (const [column, list] of columns.entries()) {
    const rank = (id: string) => {
      const near = neighbours.get(id);
      if (!near) return rows;
      const targets = [...near].flatMap((key) => (row.has(key) ? [row.get(key)!] : []));
      return targets.length ? targets.reduce((a, b) => a + b, 0) / targets.length : 0;
    };
    const ordered = list
      .map((n) => ({ ...n, target: rank(n.id) }))
      .sort((a, b) => a.target - b.target);
    let next = 0;
    for (const [i, n] of ordered.entries()) {
      const target =
        column === 0 && list.length > 1 ? (i * (rows - 1)) / (list.length - 1) : n.target;
      const slot = Math.max(next, Math.min(rows - list.length + i, Math.round(target)));
      row.set(n.id, slot);
      next = slot + 1;
      tiles.push({
        id: n.id,
        kind: n.kind,
        left: Math.round(((width - gutter - tileWidth) * (2 - column)) / 2),
        top: 24 + slot * step,
        width: tileWidth,
        height: tileHeight,
      });
    }
  }
  return { tiles, height: rows ? rows * step : 0 };
}

// Each cubic stays in one clear strip. A device bypasses the middle
// column between rows; machine arcs have their own strip on the right.
function connect(
  id: string,
  style: EdgeStyle,
  a: Tile,
  b: Tile,
  width: number,
  tiles: Tile[],
): Segment {
  const x = a.left + a.width;
  const arc = a.left === b.left;
  const end = arc ? x : b.left;
  const direction = Math.sign(b.top - a.top);
  const offset = style === "registered" ? 7 : style === "through" ? -7 : 0;
  const y = a.top + a.height / 2 + offset + direction * 5;
  const z = b.top + b.height / 2 + offset - direction * 5;
  const points: Point[] = [[x, y]];
  if (arc) {
    const span = Math.abs(a.top - b.top) / (a.height + 32);
    const bend = x + Math.min(width - x - 4, (width - x) * (0.35 + span * 0.15));
    points.push([bend, y], [bend, z], [end, z]);
  } else if (
    a.kind === "device" &&
    b.kind === "machine" &&
    (direction || tiles.some((n) => n.kind === "relay" && n.top === a.top))
  ) {
    const gap = (end - x - a.width) / 2;
    const step = a.height + 32;
    const lane = Math.ceil(Math.abs(a.top - b.top) / step / 2);
    const cross =
      Math.min(a.top, b.top) + (direction ? lane * step - 16 : -12) + offset + direction * 3;
    const u = x + gap,
      v = end - gap;
    points.push(
      [x + gap * 0.6, y],
      [x + gap * 0.4, cross],
      [u, cross],
      [u, cross],
      [v, cross],
      [v, cross],
      [end - gap * 0.4, cross],
      [end - gap * 0.6, z],
      [end, z],
    );
  } else {
    const mid = (x + end) / 2;
    points.push([mid, y], [mid, z], [end, z]);
  }
  const xs = points.map((p) => p[0]),
    ys = points.map((p) => p[1]);
  const left = Math.floor(Math.min(...xs)) - 3,
    top = Math.floor(Math.min(...ys)) - 3;
  return {
    id,
    style,
    from: a.id,
    to: b.id,
    points,
    left,
    top,
    width: Math.ceil(Math.max(...xs)) - left + 3,
    height: Math.ceil(Math.max(...ys)) - top + 3,
  };
}

export function diagram(
  graph: NetworkGraph,
  width: number,
  scale: number,
  previous?: Diagram,
): Diagram {
  if (width < 64)
    return { roster: "", signature: "", tiles: [], idle: [], routes: [], segments: [], height: 0 };
  // Share the web map's route expansion, including unknown intermediaries.
  const { nodes, edges } = networkLayout(graph, width);
  const neighbours = new Map<string, Set<string>>();
  const routes = new Map<string, Route>();
  for (const { ends, style } of edges) {
    const id = JSON.stringify([style, ...ends]);
    routes.set(id, { id, ends, style, hops: [] });
    for (const [i, key] of ends.entries()) {
      if (!neighbours.has(key)) neighbours.set(key, new Set());
      if (i) neighbours.get(key)!.add(ends[i - 1]!);
      if (i + 1 < ends.length) neighbours.get(key)!.add(ends[i + 1]!);
    }
  }
  const roster = JSON.stringify([
    width,
    scale,
    nodes.map((n) => JSON.stringify([n.kind, n.id, neighbours.has(n.id)])).sort(),
  ]);
  const signature = JSON.stringify([roster, [...routes.keys()].sort()]);
  if (previous?.signature === signature) return previous;
  const keep = previous?.roster === roster;
  const { tiles, height } = keep ? previous : place(nodes, neighbours, width, scale);
  const idle = keep
    ? previous.idle
    : nodes.filter((n) => n.kind === "device" && !neighbours.has(n.id)).map((n) => n.id);
  const at = new Map(tiles.map((n) => [n.id, n]));
  const old = new Map(keep ? previous.segments.map((s) => [s.id, s]) : []);
  const segments = new Map<string, Segment>();
  for (const route of routes.values()) {
    for (let i = 1; i < route.ends.length; i++) {
      let a = at.get(route.ends[i - 1]!)!,
        b = at.get(route.ends[i]!)!;
      if (a === b) continue;
      if (a.left > b.left || (a.left === b.left && a.top > b.top)) [a, b] = [b, a];
      const id = JSON.stringify([route.style, a.id, b.id]);
      route.hops.push(id);
      if (!segments.has(id))
        segments.set(id, old.get(id) ?? connect(id, route.style, a, b, width, tiles));
    }
  }
  return {
    roster,
    signature,
    tiles,
    idle,
    height,
    routes: [...routes.values()],
    segments: [...segments.values()],
  };
}
