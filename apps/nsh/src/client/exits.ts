import { create, fromBinary } from "@bufbuild/protobuf";
import { Failure, type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  addExit,
  createExitOffer,
  decodeExitOffer,
  type Engine,
  EXIT_GRANTS,
  EXIT_PARTICIPATION,
  EXITS,
  type Exit,
  ExitEntrySchema,
  type ExitGrant,
  ExitGrantSchema,
  type ExitParticipation,
  ExitParticipationSchema,
  ExitSchema,
  type ExitStatus,
  exitStatuses,
  hostedExitEngines,
  removeExit,
  revokeExitGrant,
  setExitParticipation,
} from "@vandra/app";
import { PreviousWrite, SettingsWrites } from "./device-commands.ts";
import { hex } from "./outbox.ts";
import { nodeAccessLost, SettingsMirrors } from "./settings-mirrors.ts";
import { READ_TIMEOUT_MS, readWithin, withSignal } from "./timeout.ts";
import type { WriteRecovery } from "./write-recovery.ts";

export type ExitSnapshot = {
  exits: Exit[];
  grants: ExitGrant[];
  participation?: ExitParticipation;
  statuses: ExitStatus[];
  engines: Engine[];
  pending: boolean;
  recoveries?: WriteRecovery[];
  syncing?: boolean;
  pendingActions: ReadonlySet<string>;
  error: string;
};
const empty = (): ExitSnapshot => ({
  exits: [],
  grants: [],
  participation: undefined,
  statuses: [],
  engines: [],
  pending: false,
  pendingActions: new Set(),
  error: "",
});

export class ExitClient {
  snapshot = empty();
  #remote?: Remote;
  #page?: "exits" | "lending";
  #generation = 0;
  #streams = new SettingsMirrors(
    (syncing) => this.#update({ syncing }),
    (cause) => this.#failed(cause),
  );
  #failed(cause: unknown) {
    if (nodeAccessLost(cause)) this.attach(undefined);
    this.#update({ error: String(cause) });
  }
  #node = "";
  #timer?: ReturnType<typeof setTimeout>;
  #pollAbort?: AbortController;
  #writes = new SettingsWrites(() => this.#publishBusy());
  stopWaiting(key: string) {
    this.#writes.stop(this.#node, key);
  }
  #listeners = new Set<(snapshot: ExitSnapshot) => void>();
  pruneNodes(present: ReadonlySet<string>) {
    this.#writes.pruneNodes(present);
  }

  watch(listener: (snapshot: ExitSnapshot) => void) {
    this.#listeners.add(listener);
    listener(this.snapshot);
    return () => {
      this.#listeners.delete(listener);
    };
  }
  #update(value: Partial<ExitSnapshot>) {
    const generation = this.#generation;
    const current = () => generation === this.#generation;
    const recoveries = this.#writes.recoveries(this.#node, this.#remote, current);
    this.snapshot = { ...this.snapshot, ...value, recoveries };
    for (const listener of this.#listeners) listener(this.snapshot);
  }
  attach(remote?: Remote, node = "") {
    if (!node || node !== this.#node) this.#update(empty());
    this.#node = node;
    if (!node && !remote) this.#writes.clear();
    this.#remote = remote;
    this.select(this.#page);
  }
  select(page?: "exits" | "lending") {
    const generation = ++this.#generation;
    this.#page = page;
    clearTimeout(this.#timer);
    this.#pollAbort?.abort();
    this.#pollAbort = undefined;
    this.#streams.close();
    const pendingActions = this.#writes.pending(this.#node);
    this.#update({ pendingActions, pending: pendingActions.size > 0, syncing: false, error: "" });
    const remote = this.#remote;
    if (!page || !remote) return;
    if (page === "exits") {
      this.#streams.watch(remote, EXITS, (held) =>
        this.#update({
          exits: Array.from(held?.rows() ?? [], (row) => fromBinary(ExitSchema, row.data)),
        }),
      );
    } else {
      this.#streams.watch(remote, EXIT_GRANTS, (held) =>
        this.#update({
          grants: Array.from(held?.rows() ?? [], (row) => fromBinary(ExitGrantSchema, row.data)),
        }),
      );
      if (generation !== this.#generation) return;
      this.#streams.watch(remote, EXIT_PARTICIPATION, (held) => {
        const row = Array.from(held?.rows() ?? [])[0];
        this.#update({
          participation: row ? fromBinary(ExitParticipationSchema, row.data) : undefined,
        });
      });
    }
    const poll = async () => {
      this.#pollAbort?.abort();
      const ac = new AbortController();
      this.#pollAbort = ac;
      try {
        if (page === "exits") {
          const statuses = await readWithin((sig) => exitStatuses(withSignal(remote, sig)), {
            ms: READ_TIMEOUT_MS,
            signal: ac.signal,
          });
          if (generation === this.#generation) this.#update({ statuses });
        } else {
          const engines = await readWithin((sig) => hostedExitEngines(withSignal(remote, sig)), {
            ms: READ_TIMEOUT_MS,
            signal: ac.signal,
          });
          if (generation === this.#generation) this.#update({ engines });
        }
      } catch (cause) {
        if (generation === this.#generation) this.#failed(cause);
      }
      if (generation === this.#generation) this.#timer = setTimeout(poll, 10000);
    };
    if (generation === this.#generation) void poll();
  }
  #publishBusy() {
    const active = this.#writes.pending(this.#node);
    this.#update({
      pending: active.size > 0,
      pendingActions: active,
      ...(this.snapshot.recoveries?.length ? { error: "" } : {}),
    });
  }
  async #run<T>(
    actionKey: string,
    action: (remote: Remote) => Promise<T>,
    unknown: string,
  ): Promise<T> {
    if (this.snapshot.pendingActions?.has(actionKey))
      throw new Error("Wait for the current Exit request.");
    const remote = this.#remote;
    if (!remote) throw new Error("Connect to the Node first.");
    const generation = this.#generation;
    this.#update({ error: "" });
    try {
      const result = await this.#writes.submit(
        this.#node,
        actionKey,
        remote,
        (sig) => action(withSignal(remote, sig)),
        { message: unknown, retry: () => this.#run(actionKey, action, unknown) },
      );
      if (remote !== this.#remote || generation !== this.#generation) throw new Error(unknown);
      return result;
    } catch (cause) {
      const error =
        cause instanceof Failure || cause instanceof Uncertain || cause instanceof PreviousWrite
          ? cause.message
          : unknown;
      if (generation === this.#generation) {
        if (nodeAccessLost(cause)) this.#failed(cause);
        else this.#update({ error });
      }
      if (cause instanceof Uncertain || cause instanceof PreviousWrite) throw cause;
      throw new Error(error);
    }
  }
  add(code: string, addresses: string[]) {
    decodeExitOffer(code);
    return this.#run(
      "exit:add",
      (remote) => addExit(remote, code, addresses),
      "The Node did not confirm whether the Exit was added. Check the Exit list before trying again.",
    );
  }
  remove(id: string) {
    return this.#run(
      `exit:remove:${id}`,
      (remote) => removeExit(remote, id),
      "The Node did not confirm whether the Exit was removed. Check the Exit list before trying again.",
    );
  }
  participation(off: boolean) {
    return this.#run(
      "lending:participation",
      (remote) => setExitParticipation(remote, off),
      "The Node did not confirm the lending setting. Check its current state before trying again.",
    );
  }
  offer(entries: { agent: string; provider: string }[], expiresMs: bigint, label: string) {
    return this.#run(
      "lending:offer",
      (remote) =>
        createExitOffer(
          remote,
          entries.map((entry) => create(ExitEntrySchema, entry)),
          expiresMs,
          label,
        ),
      "The Node did not confirm whether the invitation was created. Creating another may leave an additional invitation active.",
    );
  }
  revoke(id: Uint8Array) {
    return this.#run(
      `lending:revoke:${hex(id)}`,
      (remote) => revokeExitGrant(remote, id),
      "The Node did not confirm whether the invitation was revoked. Check the invitation list before trying again.",
    );
  }
}
