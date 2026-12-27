import type { Mirror, Remote } from "@openvandra/keywire/state";
import {
  AppCommands,
  addWorktree,
  type Checkout,
  decodePastSession,
  decodeScratch,
  HISTORY,
  listWorktrees,
  newId,
  type PastSession,
  SCRATCH,
  type Worktrees,
} from "@vandra/app";
import { type DecodedRows, Decoding } from "./decoding.ts";
import { CommandTracker, type TrackedCommand } from "./device-commands.ts";
import { accessLost } from "./settings-mirrors.ts";
import { commandWithin, READ_TIMEOUT_MS, readWithin, withSignal } from "./timeout.ts";

type ProjectOperation = "remove" | "scratch" | "open";
export type ProjectSnapshot = {
  path: string;
  scratch: string;
  history: PastSession[];
  worktrees?: Worktrees;
  pending: boolean;
  refreshing: boolean;
  error: string;
  commands: ReadonlyMap<string, TrackedCommand<ProjectOperation>>;
};
export class ProjectClient {
  snapshot: ProjectSnapshot = {
    path: "",
    scratch: "",
    history: [],
    pending: false,
    refreshing: false,
    error: "",
    commands: new Map(),
  };
  #remote?: Remote;
  #node = "";
  #generation = 0;
  #attachGen = 0;
  #mirror?: Mirror;
  #unwatchScratch?: () => void;
  #history?: DecodedRows<PastSession>;
  #opened = new Map<string, string>();
  #active = false;
  #creatingAttachGen?: number;
  #refreshAbort?: AbortController;
  #listeners = new Set<(value: ProjectSnapshot) => void>();
  #trackers = new Map<string, CommandTracker<ProjectOperation>>();
  get #commands(): CommandTracker<ProjectOperation> {
    const node = this.#node;
    const held = this.#trackers.get(node);
    if (held) return held;
    const tracker: CommandTracker<ProjectOperation> = new CommandTracker(() => {
      if (this.#node === node && this.#trackers.get(node) === tracker)
        this.#update({ commands: tracker.snapshot(node) });
    });
    this.#trackers.set(node, tracker);
    return tracker;
  }
  constructor(private decoding = new Decoding()) {}
  // A new admission may reuse a Node key and the same past-session ids.
  // Keep outcomes across reconnects, never across a loss of membership.
  forgetNode(node?: string) {
    for (const [owner, tracker] of this.#trackers) {
      if (node !== undefined && owner !== node) continue;
      this.#trackers.delete(owner);
      for (const [key, actions] of tracker.actions(owner))
        for (const operation of actions.keys()) tracker.stopWaiting(owner, key, operation);
    }
    for (const key of this.#opened.keys())
      if (node === undefined || key.startsWith(`${node}:`)) this.#opened.delete(key);
    if (node === undefined || this.#node === node) this.attach();
  }
  watch(listener: (value: ProjectSnapshot) => void) {
    this.#listeners.add(listener);
    listener(this.snapshot);
    return () => {
      this.#listeners.delete(listener);
    };
  }
  #update(value: Partial<ProjectSnapshot>) {
    this.snapshot = { ...this.snapshot, ...value };
    for (const listener of this.#listeners) listener(this.snapshot);
  }
  #closeScratch() {
    this.#unwatchScratch?.();
    this.#unwatchScratch = undefined;
    const mirror = this.#mirror;
    this.#mirror = undefined;
    const denied = accessLost(mirror?.error);
    mirror?.close();
    if (denied) this.#update({ scratch: "" });
  }
  // Reconnecting to the same Node preserves data, so consume any denial
  // already received before dropping the old subscription handles.
  #closeMirrors() {
    this.#closeScratch();
    this.#history?.checkAccess();
    this.#history?.close();
    this.#history = undefined;
  }
  attach(remote?: Remote, node = "") {
    this.#closeMirrors();
    this.#attachGen++;
    this.#generation++;
    this.#refreshAbort?.abort();
    this.#refreshAbort = undefined;
    this.#creatingAttachGen = undefined;
    this.#remote = remote;
    const switched = !!this.#node && node !== this.#node;
    const same = !!node && this.#node === node;
    this.#node = node;
    this.#update({
      ...(same ? {} : { scratch: "", worktrees: undefined, history: [] }),
      pending: false,
      refreshing: false,
      error: "",
      commands: this.#trackers.get(node)?.snapshot(node) ?? new Map(),
    });
    this.select(this.#active && !switched, switched ? "" : this.snapshot.path);
  }
  select(active: boolean, path = "") {
    this.#closeMirrors();
    this.#generation++;
    this.#active = active;
    const replacing = !!this.#refreshAbort;
    this.#refreshAbort?.abort();
    this.#refreshAbort = undefined;
    const same = path && path === this.snapshot.path;
    this.#update({
      path,
      ...(same ? {} : { worktrees: undefined, history: [] }),
      refreshing: false,
      error: "",
    });
    if (!active || !this.#remote) return;
    const generation = this.#generation;
    this.#mirror = this.#remote.mirror(SCRATCH, () => {
      if (generation !== this.#generation || !this.#mirror) return;
      if (accessLost(this.#mirror.error)) return this.#closeScratch();
      const row = this.#mirror.get(SCRATCH);
      this.#update({ scratch: row ? decodeScratch(row.data).path : "" });
    });
    this.#unwatchScratch = this.decoding.watchAccess(() => {
      if (accessLost(this.#mirror?.error)) this.#closeScratch();
    });
    this.#history = this.decoding.follow(this.#remote, HISTORY, decodePastSession, ({ list }) => {
      if (generation === this.#generation) this.#update({ history: list });
    });
    if (path) {
      // Let the previous listing observe cancellation before querying another directory.
      if (!replacing) void this.refresh().catch(() => {});
      else
        queueMicrotask(() => {
          if (generation === this.#generation) void this.refresh().catch(() => {});
        });
    }
  }
  #require() {
    if (!this.#remote) throw new Error("Connect to the Node first.");
    return this.#remote;
  }
  async refresh(): Promise<Worktrees> {
    const path = this.snapshot.path;
    const remote = this.#require();
    this.#refreshAbort?.abort();
    const ac = new AbortController();
    this.#refreshAbort = ac;
    const generation = this.#generation;
    this.#update({ refreshing: true, error: "" });
    try {
      const worktrees = await readWithin((sig) => listWorktrees(withSignal(remote, sig), path), {
        ms: READ_TIMEOUT_MS,
        signal: ac.signal,
      });
      if (generation === this.#generation && !ac.signal.aborted) this.#update({ worktrees });
      return worktrees;
    } catch (cause) {
      if (generation === this.#generation && !ac.signal.aborted)
        this.#update({
          ...(accessLost(cause) ? { worktrees: undefined } : {}),
          error: String(cause),
        });
      throw cause;
    } finally {
      if (this.#refreshAbort === ac) {
        this.#refreshAbort = undefined;
        if (generation === this.#generation) this.#update({ refreshing: false });
      }
    }
  }
  // Creating a worktree in a large repository is slow: do not cut it off with a short timeout.
  async create(branch: string, from: string, signal?: AbortSignal): Promise<Checkout> {
    const path = this.snapshot.path;
    if (!path) throw new Error("Choose a project first.");
    if (this.#creatingAttachGen === this.#attachGen)
      throw new Error("Wait for the current project request.");
    const remote = this.#require();
    const generation = this.#generation;
    const attachGen = this.#attachGen;
    this.#creatingAttachGen = attachGen;
    this.#update({ pending: true, error: "" });
    try {
      const made = await commandWithin(
        (sig) => addWorktree(withSignal(remote, sig), path, branch, { from }),
        {
          remote,
          ms: 120_000,
          signal,
          message:
            "Worktree creation was not confirmed. Refresh the checkouts before trying again.",
        },
      );
      if (generation !== this.#generation)
        throw new Error("The project changed. Check the worktrees before trying again.");
      return made;
    } catch (cause) {
      if (generation === this.#generation) this.#update({ error: String(cause) });
      throw cause;
    } finally {
      if (this.#creatingAttachGen === attachGen) {
        this.#creatingAttachGen = undefined;
        this.#update({ pending: false });
      }
    }
  }
  stopRemoval(path: string) {
    this.#commands.stopWaiting(this.#node, path, "remove");
  }
  remove(path: string) {
    const remote = this.#require();
    return this.#commands.run(
      this.#node,
      path,
      "remove",
      (signal) => new AppCommands(withSignal(remote, signal)).removeProject(path),
      { remote },
    );
  }
  scratch(path: string) {
    const remote = this.#require();
    return this.#commands.run(
      this.#node,
      "scratch",
      "scratch",
      (signal) => new AppCommands(withSignal(remote, signal)).setScratch(path),
      { remote },
    );
  }
  async openPast(entry: PastSession, fork = false) {
    if (entry.session && !fork) return entry.session;
    const key = `${fork ? "fork" : "past"}:${entry.id}`;
    const scoped = `${this.#node}:${key}`;
    let id = this.#opened.get(scoped);
    if (!id || (fork && this.snapshot.commands.get(key)?.phase === "accepted")) {
      if (id && this.#commands.takeLate(this.#node, key, "open")) return id;
      if (!id && this.#opened.size >= 500) {
        for (const existing of this.#opened.keys()) {
          const [node, k] = existing.split(":", 2);
          const phase =
            node && k ? this.#trackers.get(node)?.snapshot(node).get(k)?.phase : undefined;
          if (phase !== "pending" && phase !== "uncertain") {
            this.#opened.delete(existing);
            break;
          }
        }
        if (this.#opened.size >= 500) throw new Error("Too many opened history entries.");
      }
      id = newId();
      this.#opened.set(scoped, id);
    }
    if (!fork && this.snapshot.commands.get(key)?.phase === "accepted") return id;
    const remote = this.#require();
    await this.#commands.run(
      this.#node,
      key,
      "open",
      (signal) =>
        fork
          ? new AppCommands(withSignal(remote, signal)).continuePast(id!, entry.id, true)
          : new AppCommands(withSignal(remote, signal)).viewPast(id!, entry.id),
      { remote },
    );
    if (remote !== this.#remote)
      throw new Error("The Node connection changed; reopen this history entry.");
    return id;
  }
  opened(key: string) {
    if (this.snapshot.commands.get(key)?.phase !== "accepted") return;
    this.#commands.takeLate(this.#node, key, "open");
    return this.#opened.get(`${this.#node}:${key}`);
  }
  check(key: string) {
    return this.#commands.check(this.#node, key, this.#require());
  }
  abandon(key: string) {
    return this.#commands.abandon(this.#node, key);
  }
}
