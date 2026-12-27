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
