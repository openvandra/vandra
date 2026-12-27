import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { type Connection, ConnectionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { networkGraph } from "../../../web/src/sessions/network.ts";
import { toldMirror, toldOn } from "./told-mirror.ts";
import { NativeTopology, type TopologyMachine } from "./topology.ts";

test("topology retains offline roster owners and removes revoked owners", async () => {
  let machines: TopologyMachine[] = [];
  let connections = new Map<string, Connection[]>();
  let closed = 0;
  const watchers = new Map<string, (state: "connected" | "disconnected") => void>();
  const topology = new NativeTopology((next, links) => {
    machines = next;
    connections = links;
  });
  const remote = (key: string) =>
    ({
      watch(fn: (state: "connected" | "disconnected") => void) {
        watchers.set(key, fn);
        fn(key === "offline" ? "disconnected" : "connected");
        return () => {
          watchers.delete(key);
        };
      },
      mirror(...asked: Parameters<Remote["mirror"]>) {
        const link = create(ConnectionSchema, { relay: "wss://relay.synthetic.example" });
        const mirror = toldMirror(
          key === "other" ? [{ id: "phone", data: toBinary(ConnectionSchema, link) }] : [],
        ).open(...asked);
        mirror.close = () => {
          closed++;
        };
        return mirror;
      },
    }) as unknown as Remote;
  const owners = ["entry", "other", "offline"].map((id) => ({ id, name: id }));
  topology.sync(owners, remote);
  await toldOn();
  const graph = networkGraph({
    machines: machines.map((m) => ({
      key: m.id,
      name: m.name,
      reached: m.connection === "connected",
    })),
    devices: [],
    relays: [],
    connections,
    own: "phone",
  });
  expect(graph.machines.map((m) => m.key).sort()).toEqual(["entry", "offline", "other"]);
  expect(graph.relays[0]?.registered).toEqual(["other"]);
  expect(graph.machines.find((m) => m.key === "offline")?.online).toBe(false);
  watchers.get("offline")?.("connected");
  expect(machines.find((m) => m.id === "offline")?.connection).toBe("connected");
  topology.sync(owners.slice(0, 2), remote);
  expect(machines.length).toBe(2);
  expect(closed).toBe(1);
  topology.close();
  expect(closed).toBe(3);
  expect(watchers.size).toBe(0);
});

test("connecting anew calls no machine offline that was there a moment ago", () => {
  let machines: TopologyMachine[] = [];
  const watchers = new Map<string, (state: "connected" | "waiting") => void>();
  const topology = new NativeTopology((next) => {
    machines = next;
  });
  const remote = (key: string) =>
    ({
      watch(fn: (state: "connected" | "waiting") => void) {
        watchers.set(key, fn);
        fn("waiting");
        return () => {};
      },
      mirror: toldMirror().open,
    }) as unknown as Remote;
  const states = () => machines.map((machine) => machine.connection);
  const owners = ["here", "lost"].map((id) => ({ id, name: id }));
  topology.sync(owners, remote);
  expect(states()).toEqual(["connecting", "connecting"]);
  watchers.get("here")!("connected");
  watchers.get("lost")!("connected");
  watchers.get("lost")!("waiting");
  expect(states()).toEqual(["connected", "disconnected"]);
  topology.close();
  topology.sync(owners, remote);
  expect(states()).toEqual(["connecting", "disconnected"]);
  topology.reset();
  topology.sync(owners, remote);
  expect(states()).toEqual(["connecting", "connecting"]);
  topology.close();
});
