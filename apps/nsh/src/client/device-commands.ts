import { type CommandOutcome, Failure, type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  CancelledError,
  COMMAND_TIMEOUT_MS,
  commandWithin,
  READ_TIMEOUT_MS,
  readWithin,
} from "./timeout.ts";

import { type RecoveryState, type WriteRecovery, writeRecovery } from "./write-recovery.ts";

export type DeviceOperation = "rename" | "keep" | "revoke";
export type TrackedCommand<Operation extends string> = {
  operation: Operation;
  phase: "pending" | "uncertain" | "accepted" | "rejected";
  error?: string;
  recovery?: WriteRecovery;
};
export type DeviceCommand = TrackedCommand<DeviceOperation>;
export type CommandActionMap<Operation extends string> = ReadonlyMap<
  string,
  ReadonlyMap<Operation, TrackedCommand<Operation>>
>;

export type CommandRunOptions = {
  /** Deadline in ms. Defaults to COMMAND_TIMEOUT_MS. Pass 0 to disable short timeout (for slow commands). */
  timeoutMs?: number;
  /** Optional Remote whose pendingCommands() supplies the wire command ID on timeout. */
  remote?: Pick<Remote, "pendingCommands">;
  signal?: AbortSignal;
  /** Called at most once when the command is accepted (normal, late, or reconciled via check()). */
  onAccepted?: (result?: Uint8Array) => void;
  /** An outer cancellation cannot tell how far an inner command progressed. */
  uncertainOnCancel?: boolean;
  /** Re-enter the owner with the original arguments and its current connection. */
  retry?: () => Promise<unknown>;
  /** Never forward wire errors for a request carrying a credential. */
  safeError?: string;
};

type Held<Operation extends string> = TrackedCommand<Operation> &
  RecoveryState & {
    retry?: CommandRunOptions["retry"];
    safeError?: string;
    key: string;
    id?: Uint8Array;
    seq: number;
    updatedAt: number;
    controller?: AbortController;
    onAccepted?: CommandRunOptions["onAccepted"];
    late?: boolean;
  };

const MAX_NODES = 16;
const MAX_COMMANDS_PER_NODE = 500;

const isUnsettled = (phase: TrackedCommand<string>["phase"]) =>
  phase === "pending" || phase === "uncertain";

const slotOf = (key: string, operation: string) => `${key}\0${operation}`;

const priorityOf = (phase: TrackedCommand<string>["phase"]) =>
  phase === "uncertain" ? 3 : phase === "pending" ? 2 : 1;

// Scoped to a Node: neither a refreshed mirror nor a reconnect settles a command.
// Tracked per (resource key, operation) so distinct resources and distinct actions
// on the same resource do not block each other.
export class CommandTracker<Operation extends string> {
  #held = new Map<string, Map<string, Held<Operation>>>();
  #checking = new Map<string, Promise<void>>();
  #seq = 0;

  constructor(private changed: () => void) {}

  clear() {
    for (const slots of this.#held.values()) {
      for (const held of slots.values()) held.retry = undefined;
    }
    this.#held.clear();
    this.#checking.clear();
  }

  // A different active Node is still admitted. Only a roster removal
  // invalidates its decisions and prevents late replies restoring them.
  pruneNodes(present: ReadonlySet<string>) {
    for (const [node, slots] of this.#held) {
      if (present.has(node)) continue;
      this.#held.delete(node);
      for (const held of slots.values()) {
        held.retry = undefined;
        held.controller?.abort();
      }
    }
    for (const key of this.#checking.keys()) {
      if (!present.has(key.slice(0, key.indexOf("\0")))) this.#checking.delete(key);
    }
  }

  protected takeLate(node: string, key: string, operation: Operation) {
    const held = this.#held.get(node)?.get(slotOf(key, operation));
    if (!held?.late) return false;
    held.late = false;
    return true;
  }

  protected dismissNotice(node: string, key: string, operation?: Operation) {
    for (const held of this.#held.get(node)?.values() ?? []) {
      if (held.key !== key || held.phase !== "uncertain") continue;
      if (operation !== undefined && held.operation !== operation) continue;
      held.error = undefined;
      this.changed();
      return true;
    }
    return false;
  }

  get(node: string, key: string, operation: Operation): TrackedCommand<Operation> | undefined {
    const held = this.#held.get(node)?.get(slotOf(key, operation));
    return held ? { operation: held.operation, phase: held.phase, error: held.error } : undefined;
  }

  /** Per-resource collapsed view (prefers uncertain > pending > latest settled). */
  snapshot(node: string): ReadonlyMap<string, TrackedCommand<Operation>> {
    const best = new Map<string, Held<Operation>>();
    for (const held of this.#held.get(node)?.values() ?? []) {
      const existing = best.get(held.key);
      if (
        !existing ||
        priorityOf(held.phase) > priorityOf(existing.phase) ||
        (priorityOf(held.phase) === priorityOf(existing.phase) &&
          held.updatedAt > existing.updatedAt)
      ) {
        best.set(held.key, held);
      }
    }
    return new Map(
      [...best].map(([key, held]) => [
        key,
        { operation: held.operation, phase: held.phase, error: held.error },
      ]),
    );
  }

  /** Per-resource, per-operation map so callers can inspect individual actions. */
  actions(
    node: string,
    target?: {
      group: "device" | "provider";
      remote: Remote | undefined;
      current: () => boolean;
    },
  ): CommandActionMap<Operation> {
    const choices = target
      ? new Map(
          this.recoveries(node, target.remote, target.current, target.group).map((choice) => [
            choice.action,
            choice,
          ]),
        )
      : undefined;
    const grouped = new Map<string, Map<Operation, TrackedCommand<Operation>>>();
    for (const held of this.#held.get(node)?.values() ?? []) {
      let map = grouped.get(held.key);
      if (!map) {
        map = new Map();
        grouped.set(held.key, map);
      }
      const recovery = choices?.get(`${target?.group}:${held.operation}:${held.key}`);
      map.set(held.operation, {
        ...(recovery ? { recovery } : {}),
        operation: held.operation,
        phase: held.phase,
        error: held.error,
      });
    }
    return grouped;
  }

  #evictSettledNode(): boolean {
    for (const [node, rows] of this.#held) {
      let hasUnsettled = false;
      for (const held of rows.values()) {
        if (isUnsettled(held.phase)) {
          hasUnsettled = true;
          break;
        }
      }
      if (!hasUnsettled) {
        this.#held.delete(node);
        return true;
      }
    }
    return false;
  }

  #evictSettledRow(rows: Map<string, Held<Operation>>): boolean {
    for (const [slot, held] of rows) {
      if (!isUnsettled(held.phase)) {
        rows.delete(slot);
        return true;
      }
    }
    return false;
  }

  #touchNode(node: string, rows: Map<string, Held<Operation>>) {
    this.#held.delete(node);
    this.#held.set(node, rows);
  }

  #touchRow(rows: Map<string, Held<Operation>>, slot: string, held: Held<Operation>) {
    rows.delete(slot);
    rows.set(slot, held);
  }

  async run(
    node: string,
    key: string,
    operation: Operation,
    send: (signal: AbortSignal) => Promise<CommandOutcome>,
    opts: CommandRunOptions = {},
  ) {
    let rows = this.#held.get(node);
    if (!rows) {
      if (this.#held.size >= MAX_NODES && !this.#evictSettledNode()) {
        throw new Error("Too many Nodes with retained commands.");
      }
      rows = new Map();
      this.#held.set(node, rows);
    } else {
      this.#touchNode(node, rows);
    }
    const slot = slotOf(key, operation);
    const previous = rows.get(slot);
    if (previous && isUnsettled(previous.phase)) {
      throw new Error("This command has not been reconciled with the Node.");
    }
    if (!previous && rows.size >= MAX_COMMANDS_PER_NODE && !this.#evictSettledRow(rows)) {
      throw new Error("Too many retained commands.");
    }
    const seq = ++this.#seq;
    const controller = new AbortController();
    const abort = () => controller.abort();
    opts.signal?.addEventListener("abort", abort, { once: true });
    if (opts.signal?.aborted) abort();
    const held: Held<Operation> = {
      controller,
      key,
      operation,
      phase: "pending",
      seq,
      updatedAt: seq,
      onAccepted: opts.onAccepted,
      safeError: opts.safeError,
    };
    this.#touchRow(rows, slot, held);
    this.changed();

    const timeoutMs = opts.timeoutMs ?? COMMAND_TIMEOUT_MS;
    const isStillCurrentUncertain = () =>
      this.#held.get(node)?.get(slot) === held && held.seq === seq && held.phase === "uncertain";
    const notifyAccepted = () => {
      const cb = held.onAccepted;
      held.onAccepted = undefined;
      cb?.();
    };

    try {
      const outcome = await commandWithin(send, {
        ms: timeoutMs,
        signal: controller.signal,
        remote: opts.remote,
        onLate: (lateOutcome) => {
          if (!isStillCurrentUncertain()) return;
          held.phase = lateOutcome.accepted ? "accepted" : "rejected";
          held.late = true;
          held.retry = undefined;
          held.error = lateOutcome.accepted ? undefined : (held.safeError ?? lateOutcome.message);
          held.id = undefined;
          held.updatedAt = ++this.#seq;
          this.#touchRow(rows!, slot, held);
          if (lateOutcome.accepted) notifyAccepted();
          else held.onAccepted = undefined;
          this.changed();
        },
        onLateError: (lateCause) => {
          if (!isStillCurrentUncertain()) return;
          if (lateCause instanceof Uncertain) {
            if (lateCause.id.length > 0 && String(held.id) !== String(lateCause.id)) {
              held.id = lateCause.id.slice();
              held.lookup = undefined;
            }
            this.changed();
          } else if (lateCause instanceof Failure) {
            held.phase = "rejected";
            held.late = true;
            held.retry = undefined;
            held.error = held.safeError ?? lateCause.message;
            held.id = undefined;
            held.onAccepted = undefined;
            held.updatedAt = ++this.#seq;
            this.#touchRow(rows!, slot, held);
            this.changed();
          }
        },
      });
      if (this.#held.get(node)?.get(slot) === held && held.seq === seq) {
        held.phase = outcome.accepted ? "accepted" : "rejected";
        held.error = outcome.accepted ? undefined : (held.safeError ?? outcome.message);
        held.updatedAt = ++this.#seq;
        this.#touchRow(rows, slot, held);
        if (outcome.accepted) notifyAccepted();
        else held.onAccepted = undefined;
      }
      if (!outcome.accepted) throw new Error(held.safeError ?? outcome.message);
    } catch (error) {
      let cause =
        error instanceof CancelledError && opts.uncertainOnCancel
          ? new Uncertain(new Uint8Array(), "The command outcome is unknown.")
          : error;
      if (held.safeError) {
        cause =
          cause instanceof Uncertain
            ? new Uncertain(cause.id, held.safeError)
            : new Error(held.safeError);
      }
      if (this.#held.get(node)?.get(slot) === held && held.seq === seq) {
        held.phase = cause instanceof Uncertain ? "uncertain" : "rejected";
        if (cause instanceof Uncertain) {
          held.retry = opts.retry;
          held.id = cause.id.length > 0 ? cause.id.slice() : undefined;
        } else {
          held.onAccepted = undefined;
        }
        held.error = cause instanceof Error ? cause.message : String(cause);
        held.updatedAt = ++this.#seq;
        this.#touchRow(rows, slot, held);
      }
      throw cause;
    } finally {
      held.controller = undefined;
      opts.signal?.removeEventListener("abort", abort);
      this.changed();
    }
  }

  stopWaiting(node: string, key: string, operation: Operation) {
    this.#held.get(node)?.get(slotOf(key, operation))?.controller?.abort();
  }

  recoveries(
    node: string,
    remote: Remote | undefined,
    current: () => boolean,
    group?: "pairing" | "review" | "join" | "device" | "provider",
  ): WriteRecovery[] {
    const rows = this.#held.get(node);
    if (!remote || !rows) return [];
    const choices: WriteRecovery[] = [];
    for (const [slot, held] of rows) {
      if (held.phase !== "uncertain" || !held.retry) continue;
      const { key, operation } = held;
      const action =
        group === "join" ? `join:${key}` : group ? `${group}:${operation}:${key}` : operation;
      choices.push(
        writeRecovery(
          held,
          action,
          () =>
            current() &&
            remote.state === "connected" &&
            this.#held.get(node)?.get(slot) === held &&
            held.phase === "uncertain",
          async () => {
            await this.check(node, key, remote, operation);
            if (held.phase === "rejected")
              throw new Error(held.error || "The Node refused the request.");
            return held.phase === "accepted";
          },
          (retrying) => {
            rows.delete(slot);
            if (!retrying) {
              held.retry = undefined;
              this.changed();
            }
          },
          // A stale UI callback must not retain the original parameters.
          () => {
            const resend = held.retry!;
            held.retry = undefined;
            return resend();
          },
        ),
      );
    }
    return choices;
  }

  async check(
    node: string,
    key: string,
    remote: Pick<Remote, "outcome">,
    operation?: Operation,
    opts?: { timeoutMs?: number; signal?: AbortSignal },
  ): Promise<void> {
    const rows = this.#held.get(node);
    if (!rows) return;
    const targets: [string, Held<Operation>][] = [];
    if (operation !== undefined) {
      const slot = slotOf(key, operation);
      const held = rows.get(slot);
      if (held?.phase === "uncertain" && held.id && held.id.length > 0) targets.push([slot, held]);
    } else {
      for (const [slot, held] of rows) {
        if (held.key === key && held.phase === "uncertain" && held.id && held.id.length > 0) {
          targets.push([slot, held]);
        }
      }
    }
    for (const [slot, held] of targets) {
      const checkKey = `${node}\0${slot}\0${held.seq}`;
      const existing = this.#checking.get(checkKey);
      if (existing) {
        await existing;
        continue;
      }
      const id = held.id!;
      const seq = held.seq;
      held.lookup = "checking";
      const work = (async () => {
        const result = await readWithin(() => remote.outcome(id), {
          ms: opts?.timeoutMs ?? READ_TIMEOUT_MS,
          signal: opts?.signal,
          message: "Could not check the command outcome in time. Try again.",
        }).catch((error) => {
          if (held.safeError) throw new Error(held.safeError);
          throw error;
        });
        if (this.#held.get(node)?.get(slot) !== held || held.seq !== seq) return;
        if (held.phase !== "uncertain" || id !== held.id) return;
        if (result.state !== "accepted" && result.state !== "rejected") {
          held.lookup = result.state === "unknown" ? "missing" : "pending";
          return;
        }
        held.retry = undefined;
        held.phase = result.state;
        held.error = result.state === "rejected" ? (held.safeError ?? result.message) : undefined;
        held.id = undefined;
        held.updatedAt = ++this.#seq;
        this.#touchRow(rows, slot, held);
        if (result.state === "accepted") {
          const cb = held.onAccepted;
          held.onAccepted = undefined;
          cb?.(result.result);
        } else {
          held.onAccepted = undefined;
        }
        this.changed();
      })().finally(() => {
        if (this.#checking.get(checkKey) === work) this.#checking.delete(checkKey);
        if (held.retry && held.id === id && this.#held.get(node)?.get(slot) === held) {
          if (held.lookup === "checking") held.lookup = "failed";
          this.changed();
        }
      });
      this.#checking.set(checkKey, work);
      if (held.retry) this.changed();
      await work;
    }
  }

  /**
   * Explicitly releases an uncertain command so the user can move on.
   * Does not cancel a command that may already have reached the Node.
   */
  abandon(node: string, key: string, operation?: Operation): boolean {
    const rows = this.#held.get(node);
    if (!rows) return false;
    let removed = false;
    if (operation !== undefined) {
      const slot = slotOf(key, operation);
      const held = rows.get(slot);
      if (held?.phase === "uncertain") {
        held.retry = undefined;
        rows.delete(slot);
        removed = true;
      }
    } else {
      for (const [slot, held] of [...rows]) {
        if (held.key === key && held.phase === "uncertain") {
          held.retry = undefined;
          rows.delete(slot);
          removed = true;
        }
      }
    }
    if (removed) this.changed();
    return removed;
  }
}

export class DeviceCommands extends CommandTracker<DeviceOperation> {}

// Allow and deny decide the same request. Keep the actual choice in the
// snapshot, but reserve both choices before dispatching either one.
export class DecisionCommands extends CommandTracker<"allow" | "deny"> {
  override abandon(node: string, key: string) {
    // Dismiss only the message. The request still has a decision on the wire.
    return this.dismissNotice(node, key);
  }

  async decide(
    node: string,
    id: string,
    allow: boolean,
    send: (signal: AbortSignal) => Promise<CommandOutcome>,
    remote: Remote,
    retry: () => Promise<unknown>,
  ) {
    const previous = this.snapshot(node).get(id);
    if (previous && previous.phase !== "rejected")
      throw new Error("This request already has a decision. Check its outcome first.");
    return this.run(node, id, allow ? "allow" : "deny", send, { remote, retry });
  }
}

// Communicate the previous outcome without resolving the caller's new intent
// (which could clear new form input or imply that the opposite choice won).
export class PreviousWrite extends Error {}

export class SettingsWrites extends CommandTracker<string> {
  pending(node: string) {
    const actions = new Set<string>();
    for (const command of this.snapshot(node).values())
      if (command.phase === "pending") actions.add(command.operation);
    return actions;
  }

  stop(node: string, action: string) {
    for (const [key, command] of this.snapshot(node))
      if (command.operation === action) this.stopWaiting(node, key, action);
  }

  async submit<T>(
    node: string,
    action: string,
    remote: Remote,
    send: (signal: AbortSignal) => Promise<T>,
    opts: {
      key?: string;
      timeoutMs?: number;
      commit?: (value: T) => void;
      recover?: (result: Uint8Array) => T;
      message?: string;
      retry?: CommandRunOptions["retry"];
    } = {},
  ): Promise<T> {
    const key = opts.key ?? action;
    const previous = this.snapshot(node).get(key);
    if (previous?.phase === "pending")
      throw new PreviousWrite("Wait for the current Node request.");
    if (
      previous &&
      (previous.phase === "uncertain" || this.takeLate(node, key, previous.operation))
    ) {
      if (previous.phase === "uncertain") {
        await this.check(node, key, remote);
        this.takeLate(node, key, previous.operation);
      }
      const checked = this.snapshot(node).get(key);
      if (checked?.phase === "accepted")
        throw new PreviousWrite("The Node accepted the previous request. No new change was sent.");
      if (checked?.phase === "rejected")
        throw new PreviousWrite(checked.error || "The Node refused the previous request.");
      throw new PreviousWrite(
        "The outcome is unknown. Review the previous request before making another change.",
      );
    }
    let reply: { value: T } | undefined;
    try {
      await this.run(
        node,
        key,
        action,
        async (signal) => {
          reply = { value: await send(signal) };
          return { accepted: true };
        },
        {
          remote,
          timeoutMs: opts.timeoutMs,
          retry: opts.retry,
          onAccepted: (result) => {
            if (reply) opts.commit?.(reply.value);
            else if (result && opts.recover) opts.commit?.(opts.recover(result));
          },
        },
      );
      return reply!.value;
    } catch (cause) {
      if (!(cause instanceof Uncertain)) throw cause;
      throw new Uncertain(
        cause.id,
        `${opts.message ?? cause.message} The outcome is unknown. Check the previous request before retrying.`,
      );
    }
  }
}
