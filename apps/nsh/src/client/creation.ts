import type { Remote } from "@openvandra/keywire/state";
import { AppCommands, newId } from "@vandra/app";
import { CommandTracker, type TrackedCommand } from "./device-commands.ts";
import { withSignal } from "./timeout.ts";

export type CreationSnapshot = { session?: string; command?: TrackedCommand<"create"> };
export class SessionCreation {
  snapshot: CreationSnapshot = {};
  #remote?: Remote;
  #node = "";
  #sessions = new Map<string, string>();
  #listeners = new Set<(snapshot: CreationSnapshot) => void>();
  #commands = new CommandTracker<"create">(() => this.#publish());
  #publish() {
    this.snapshot = {
      session: this.#sessions.get(this.#node),
      command: this.#commands.snapshot(this.#node).get("create"),
    };
    for (const listener of this.#listeners) listener(this.snapshot);
  }
  watch(listener: (snapshot: CreationSnapshot) => void) {
    this.#listeners.add(listener);
    listener(this.snapshot);
    return () => {
      this.#listeners.delete(listener);
    };
  }
  attach(remote?: Remote, node = "") {
    this.#remote = remote;
    this.#node = node;
    this.#publish();
  }
  async create(
    project: string,
    agent: string,
    settings: Parameters<AppCommands["createSession"]>[4],
  ) {
    const remote = this.#remote;
    if (!remote) throw new Error("Connect to the Node first.");
    const phase = this.snapshot.command?.phase;
    if (phase === "pending" || phase === "uncertain")
      throw new Error("Check the previous creation outcome before starting another conversation.");
    if (!this.#sessions.has(this.#node) && this.#sessions.size >= 16) {
      for (const node of this.#sessions.keys()) {
        const held = this.#commands.snapshot(node).get("create")?.phase;
        if (held !== "pending" && held !== "uncertain") {
          this.#sessions.delete(node);
          break;
        }
      }
      if (!this.#sessions.has(this.#node) && this.#sessions.size >= 16)
        throw new Error("Too many Nodes with retained creation outcomes.");
    }
    const id = newId();
    this.#sessions.set(this.#node, id);
    await this.#commands.run(
      this.#node,
      "create",
      "create",
      (signal) =>
        new AppCommands(withSignal(remote, signal)).createSession(
          id,
          "New conversation",
          project,
          agent,
          settings,
        ),
      { remote },
    );
    if (remote !== this.#remote)
      throw new Error("The Node connection changed; check the creation outcome.");
    return id;
  }
  async check() {
    const remote = this.#remote;
    if (!remote) throw new Error("Connect to the Node first.");
    await this.#commands.check(this.#node, "create", remote);
    if (remote !== this.#remote) return;
    return this.snapshot.command?.phase === "accepted" ? this.snapshot.session : undefined;
  }
  abandon() {
    if (this.#commands.abandon(this.#node, "create", "create")) {
      this.#sessions.delete(this.#node);
      this.#publish();
    }
  }
}

// Each source message has its own slot. The operation names the destination
// session, so even a retry after a missing wire outcome uses the same ID.
export class ForkCommands extends CommandTracker<string> {
  constructor(
    private readonly target: () => { remote: Remote | undefined; current: () => boolean },
  ) {
    super(() => {});
  }

  async fork(
    node: string,
    from: string,
    at: string,
    settings: Parameters<AppCommands["forkSession"]>[3],
  ): Promise<string> {
    const key = JSON.stringify([from, at]);
    const previous = this.snapshot(node).get(key);
    if (previous) {
      const id = previous.operation;
      if (previous.phase === "pending") throw new Error("Wait for the current fork.");
      if (this.takeLate(node, key, id)) {
        if (previous.phase === "accepted") return id;
        throw new Error(previous.error || "The Node refused the fork.");
      }
      if (previous.phase === "uncertain") {
        const { remote, current } = this.target();
        const choice = () => this.recoveries(node, remote, current).find((r) => r.action === id);
        const recovery = choice();
        if (!recovery || recovery.status === "no-id")
          throw new Error("Cannot check the previous fork. Check the Node's conversations.");
        if (recovery.status === "missing") {
          await recovery.retry();
          return id;
        }
        try {
          if (await recovery.check()) return id;
        } catch (cause) {
          // The original reply can settle the fork even if the lookup failed.
          const reply = this.get(node, key, id);
          if (reply?.phase === "accepted") return id;
          if (reply?.phase === "rejected")
            throw new Error(reply.error || "The Node refused the fork.");
          throw cause;
        } finally {
          this.takeLate(node, key, id);
        }
        if (!current()) throw new Error("The Node connection changed. Check the previous fork.");
        throw new Error(
          choice()?.status === "missing"
            ? "The Node has no record of the fork. Choose Fork again to retry."
            : "The previous fork is still unconfirmed. Choose Fork again to check.",
        );
      }
    }
    const id = newId();
    const send = (): Promise<void> => {
      const { remote, current } = this.target();
      if (!remote || !current()) throw new Error("The Node is disconnected.");
      return this.run(
        node,
        key,
        id,
        (sig) => new AppCommands(withSignal(remote, sig)).forkSession(id, from, at, settings),
        { remote, retry: send },
      );
    };
    await send();
    return id;
  }
}
