import { Failure, type Remote } from "@openvandra/keywire/state";
import { listEngines, openBridge } from "@vandra/app";
import type { BridgeMachine, BridgeSource } from "../views/BridgeSourcePicker.tsx";
import { accessLost } from "./settings-mirrors.ts";
import { COMMAND_TIMEOUT_MS, commandWithin, readWithin, withSignal } from "./timeout.ts";

export type BridgePeer = { id: string; name: string; remote: Remote };
export type BridgeSnapshot = {
  machines: BridgeMachine[];
  loading: boolean;
  phase: "idle" | "pending" | "uncertain" | "ready" | "rejected";
  source?: BridgeSource;
  provider?: string;
  error: string;
};
export class NativeBridges {
  snapshot: BridgeSnapshot = { machines: [], loading: false, phase: "idle", error: "" };
  #remote?: Remote;
  #peers?: () => Promise<BridgePeer[]>;
  #generation = 0;
  #node = "";
  #reading?: AbortController;
  remove(id: string) {
    if (this.snapshot.source?.node === id) this.#generation++;
    this.#reading?.abort();
    this.#update({
      machines: this.snapshot.machines.filter((m) => m.id !== id),
      loading: false,
      ...(this.snapshot.source?.node === id
        ? { source: undefined, provider: undefined, phase: "idle" }
        : {}),
    });
  }
  #listeners = new Set<(state: BridgeSnapshot) => void>();
  watch(fn: (state: BridgeSnapshot) => void) {
    this.#listeners.add(fn);
    fn(this.snapshot);
    return () => {
      this.#listeners.delete(fn);
    };
  }
  #update(value: Partial<BridgeSnapshot>) {
    this.snapshot = { ...this.snapshot, ...value };
    for (const fn of this.#listeners) fn(this.snapshot);
  }
  attach(remote?: Remote, peers?: () => Promise<BridgePeer[]>, node = "") {
    this.#reading?.abort();
    const same = node && this.#node === node;
    this.#node = node;
    this.#generation++;
    this.#remote = remote;
    this.#peers = peers;
    this.#update({
      machines: same ? this.snapshot.machines : [],
      loading: false,
      phase: same
        ? this.snapshot.phase === "pending"
          ? "uncertain"
          : this.snapshot.phase
        : "idle",
      source: same ? this.snapshot.source : undefined,
      provider: same ? this.snapshot.provider : undefined,
      error: "",
    });
  }
  async load() {
    if (!this.#remote || !this.#peers || this.snapshot.loading) return;
    const generation = this.#generation;
    this.#update({ loading: true, error: "" });
    try {
      const ac = new AbortController();
      this.#reading = ac;
      const peers = await readWithin(() => this.#peers!(), { signal: ac.signal });
      const machines = new Map(this.snapshot.machines.map((m) => [m.id, m]));
      const failed: string[] = [];
      const publish = () => {
        if (!ac.signal.aborted && generation === this.#generation)
          this.#update({
            machines: peers.flatMap((p) => machines.get(p.id) ?? []),
            error: failed.length
              ? `Could not read accounts from ${failed.join(", ")}. Try again.`
              : "",
          });
      };
      publish();
      await Promise.all(
        peers.map(async (peer) => {
          try {
            const engines = await readWithin((sig) => listEngines(withSignal(peer.remote, sig)), {
              signal: ac.signal,
            });
            machines.set(peer.id, { id: peer.id, name: peer.name, engines });
          } catch (error) {
            if (accessLost(error)) machines.delete(peer.id);
            failed.push(peer.name);
          }
          publish();
        }),
      );
    } catch (cause) {
      if (generation === this.#generation && !this.#reading?.signal.aborted)
        this.#update({ error: String(cause) });
    } finally {
      if (generation === this.#generation) this.#update({ loading: false });
    }
  }
  async open(source: BridgeSource) {
    if (this.snapshot.phase === "pending" || this.snapshot.phase === "uncertain")
      throw new Error("Check the previous bridge outcome first.");
    const machine = this.snapshot.machines.find((machine) => machine.id === source.node);
    const engine = machine?.engines.find((engine) => engine.agent === source.engine);
    if (
      !engine ||
      (source.engineProvider
        ? !engine.providers.some((provider) => provider.id === source.engineProvider)
        : !engine.models.length)
    )
      throw new Error("Choose an account offered by this Node.");
    return this.#open(source);
  }
  check() {
    if (this.snapshot.phase !== "uncertain" || !this.snapshot.source)
      throw new Error("There is no bridge outcome to check.");
    // openBridge returns the Node's kept bridge for this exact source tuple.
    return this.#open(this.snapshot.source);
  }
  async #open(source: BridgeSource) {
    const remote = this.#remote;
    if (!remote) throw new Error("Connect to the Node first.");
    const generation = this.#generation;
    this.#update({ phase: "pending", source, provider: undefined, error: "" });
    try {
      const provider = await commandWithin((sig) => openBridge(withSignal(remote, sig), source), {
        remote,
        ms: COMMAND_TIMEOUT_MS,
      });
      if (generation !== this.#generation) return;
      this.#update({ phase: "ready", provider });
    } catch (cause) {
      if (generation !== this.#generation) return;
      this.#update({
        phase: cause instanceof Failure ? "rejected" : "uncertain",
        error: String(cause),
      });
    }
  }
}
