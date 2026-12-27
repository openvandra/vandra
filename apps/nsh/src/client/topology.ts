import type { Remote } from "@openvandra/keywire/state";
import { CONNECTIONS, type Connection, decodeConnection } from "@vandra/app";
import type { Route } from "../../../web/src/sessions/network.ts";
import { type DecodedRows, type Decoder, Decoding } from "./decoding.ts";

export type TopologyMachine = {
  id: string;
  name: string;
  os?: string;
  connection: "connecting" | "connected" | "disconnected";
  route?: Route;
};

// How long a machine may take to answer before it counts as away.
const patience = 10_000;

// Keep roster membership separate from reachability: disconnected owners remain visible.
export class NativeTopology {
  #nodes = new Map<
    string,
    { machine: TopologyMachine; links?: DecodedRows<Connection>; unwatch?: () => void }
  >();
  // Those that were away when last asked: connecting anew is no reason to hope.
  #away = new Set<string>();
  #waiting = new Map<string, ReturnType<typeof setTimeout>>();
  #routes = new Map<string, Route>();
  constructor(
    private publish: (machines: TopologyMachine[], connections: Map<string, Connection[]>) => void,
    private decoding: Decoder = new Decoding(),
  ) {}
  #emit() {
    this.publish(
      [...this.#nodes.values()].map(({ machine }) => ({
        ...machine,
        route: this.#routes.get(machine.id),
      })),
      new Map([...this.#nodes].map(([key, node]) => [key, node.links?.list ?? []])),
    );
  }
  sync(machines: Omit<TopologyMachine, "connection" | "route">[], remote: (key: string) => Remote) {
    const keys = new Set(machines.map((machine) => machine.id));
    for (const [key, node] of this.#nodes) {
      if (keys.has(key)) continue;
      node.unwatch?.();
      node.links?.close();
      this.#answered(key);
      this.#away.delete(key);
      this.#nodes.delete(key);
    }
    for (const machine of machines) {
      const existing = this.#nodes.get(machine.id);
      if (existing) {
        Object.assign(existing.machine, machine);
        continue;
      }
      const node: {
        machine: TopologyMachine;
        links?: DecodedRows<Connection>;
        unwatch?: () => void;
      } = {
        machine: {
          ...machine,
          connection: this.#away.has(machine.id) ? "disconnected" : "connecting",
        },
      };
      this.#nodes.set(machine.id, node);
      const client = remote(machine.id);
      node.unwatch = client.watch((state) => {
        if (state === "connected") {
          this.#answered(machine.id);
          this.#away.delete(machine.id);
          node.machine.connection = "connected";
        } else if (node.machine.connection === "connected") {
          this.#gone(machine.id);
        }
        this.#emit();
      });
      if (node.machine.connection === "connecting")
        this.#waiting.set(
          machine.id,
          setTimeout(() => {
            this.#gone(machine.id);
            this.#emit();
          }, patience),
        );
      node.links = this.decoding.follow(client, CONNECTIONS, decodeConnection, () => this.#emit());
    }
    this.#emit();
  }
  #answered(id: string) {
    clearTimeout(this.#waiting.get(id));
    this.#waiting.delete(id);
  }
  #gone(id: string) {
    this.#answered(id);
    this.#away.add(id);
    this.#nodes.get(id)!.machine.connection = "disconnected";
  }
  routes(routes: Map<string, Route>) {
    this.#routes = routes;
    this.#emit();
  }
  close() {
    for (const [id, node] of this.#nodes) {
      this.#answered(id);
      node.unwatch?.();
      node.links?.close();
    }
    this.#nodes.clear();
    this.#routes.clear();
  }
  reset() {
    this.close();
    this.#away.clear();
  }
}
