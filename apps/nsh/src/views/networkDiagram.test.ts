import { create } from "@bufbuild/protobuf";
import { DeviceSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { networkGraph } from "../../../web/src/sessions/network.ts";
import { diagram, labels } from "./networkDiagram.ts";

const gate = "wss://gate.test";
function sample() {
  const graph = networkGraph({
    machines: ["Elm", "Fir", "Bay"].map((key) => ({ key, name: key, reached: true })),
    devices: ["idle", "phone", "pad"].map((key, i) =>
      create(DeviceSchema, {
        key,
        name: "Pocket",
        temporary: key === "pad",
        pairedMs: BigInt(i * 86_400_000),
      }),
    ),
    own: "phone",
    connections: new Map(),
    relays: [gate],
  });
  graph.relays[0]!.registered = ["Elm", "Fir", "Bay"];
  graph.links = [
    { a: "phone", b: "Fir", route: { kind: "direct" } },
    { a: "pad", b: "Bay", route: { kind: "relayed", relay: gate } },
  ];
  graph.machineLinks = [
    { a: "Elm", b: "Bay", route: { kind: "direct" } },
    { a: "Fir", b: "Bay", route: { kind: "forwarded", through: "Elm" } },
  ];
  return graph;
}

test("every hop meets its tiles and stays outside all labels, including on a resize", () => {
  for (const width of [264, 390, 466, 600, 951, 1140]) {
    for (const scale of [1, 1.5]) {
      const { tiles, segments, height, idle } = diagram(sample(), width, scale);
      expect(idle).toEqual(["idle"]);
      expect(segments.length).toBe(9);
      for (const { from, to, points } of segments) {
        for (const [id, index] of [
          [from, 0],
          [to, points.length - 1],
        ] as const) {
          const box = tiles.find((n) => n.id === id)!;
          const [x, y] = points[index]!;
          expect(x === box.left || x === box.left + box.width).toBe(true);
          expect(y > box.top && y < box.top + box.height).toBe(true);
        }
        for (let i = 0; i < points.length - 1; i += 3) {
          for (let step = 0; step <= 100; step++) {
            const t = step / 100;
            const u = 1 - t;
            const at = (k: 0 | 1) =>
              u ** 3 * points[i]![k] +
              3 * u * u * t * points[i + 1]![k] +
              3 * u * t * t * points[i + 2]![k] +
              t ** 3 * points[i + 3]![k];
            const x = at(0),
              y = at(1);
            if (x < 1 || x > width - 1 || y < 1 || y > height - 1)
              throw new Error("Clipped stroke");
            for (const n of tiles)
              if (
                x > n.left + 0.001 &&
                x < n.left + n.width - 0.001 &&
                y > n.top &&
                y < n.top + n.height
              )
                throw new Error(`${from} to ${to} under ${n.id}`);
          }
        }
      }
    }
  }
});

test("a missing endpoint is skipped but an unknown relay still gives an indirect path", () => {
  const graph = sample();
  graph.links = [
    { a: "missing", b: "Elm", route: { kind: "direct" } },
    { a: "phone", b: "Bay", route: { kind: "relayed", relay: "missing" } },
  ];
  graph.relays = [];
  graph.machineLinks = [];
  expect(diagram(graph, 0, 1).segments).toEqual([]);
  const map = diagram(graph, 390, 1);
  expect(map.segments.map((s) => s.style)).toEqual(["through"]);
  expect(map.tiles.find((n) => n.id === "phone")!.top).toBe(
    map.tiles.find((n) => n.id === "Bay")!.top,
  );
});

test("refreshing status or a single route preserves unaffected positions and strokes", () => {
  const graph = sample();
  const first = diagram(graph, 600, 1);
  graph.devices[1]!.online = true;
  graph.machineLinks.reverse();
  graph.machines.reverse();
  expect(diagram(graph, 600, 1, first) === first).toBe(true);
  graph.links[0]!.route = { kind: "relayed", relay: gate };
  const next = diagram(graph, 600, 1, first);
  expect(next.tiles).toEqual(first.tiles);
  const arc = first.segments.find((s) => s.style === "direct" && s.from === "Elm")!;
  expect(next.segments.includes(arc)).toBe(true);
  expect(next.segments.some((s) => s.style === "direct" && s.from === "phone")).toBe(false);
});

test("same-minute twins use distinct stable hints without exposing key or URL material", () => {
  const graph = sample();
  for (const d of [...graph.devices, ...graph.temporary]) {
    d.tell = "key";
    d.device.pairedMs = 0n;
    d.device.key = `private-${d.device.key}`;
  }
  graph.relays[0]!.url = "invalid?private-secret";
  const names = labels(graph, false);
  const hints = ["pad", "phone", "idle"].map((id) => names.get(`private-${id}`)!.hint);
  expect(new Set(hints).size).toBe(3);
  expect(JSON.stringify([...names.values()]).includes("private")).toBe(false);
  graph.devices.reverse();
  for (const [id, name] of labels(graph, false)) expect(name).toEqual(names.get(id));
});

test("map labels keep the system and device fallback even when the layout is reused", () => {
  const graph = sample();
  const [idle, phone] = graph.devices;
  idle!.device.os = "other";
  phone!.device.os = "ios";
  graph.temporary[0]!.device.os = "android";
  const layout = diagram(graph, 390, 1);
  for (const [index, os] of ["macos", "windows", "linux", "other"].entries()) {
    graph.machines[0]!.os = os;
    const shown = labels(graph, index % 2 === 0);
    expect(shown.get("Elm")!.os).toBe(os);
    expect(shown.get("phone")!.os).toBe("ios");
    expect(shown.get("phone")!.fallback).toBe("SmartPhone01");
    expect(shown.get("pad")!.os).toBe("android");
    expect(shown.get("idle")!.fallback).toBe("Browser");
    expect(diagram(graph, 390, 1, layout) === layout).toBe(true);
  }
});
