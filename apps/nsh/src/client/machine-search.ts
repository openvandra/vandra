import type { Remote } from "@openvandra/keywire/state";
import {
  decodePastSession,
  HISTORY,
  type PastSession,
  type SearchResults,
  search,
} from "@vandra/app";
import { type DecodedRows, type Decoder, Decoding } from "./decoding.ts";
import { readWithin, withSignal } from "./timeout.ts";

// MachineAnswer is what one machine answered a search with, or why not.
export type MachineAnswer = { key: string; out?: SearchResults; error?: unknown };

// MachineSearch asks the Network's machines what was said, each its own
// Node, and while a search is shown mirrors each one's agents' history,
// which names what they find and opens it.
export class MachineSearch {
  history: ReadonlyMap<string, readonly PastSession[]> = new Map();
  #remotes = new Map<string, Remote>();
  #mirrors = new Map<string, DecodedRows<PastSession>>();
  #read = new Map<string, readonly PastSession[]>();
  #holds = 0;
  constructor(private decoding: Decoder = new Decoding()) {}
  #listeners = new Set<(history: ReadonlyMap<string, readonly PastSession[]>) => void>();

  watch(listener: (history: ReadonlyMap<string, readonly PastSession[]>) => void) {
    this.#listeners.add(listener);
    listener(this.history);
    return () => {
      this.#listeners.delete(listener);
    };
  }

  // sync follows the roster: one remote per machine key.
  sync(keys: readonly string[], remote: (key: string) => Remote) {
    const wanted = new Set(keys);
    for (const key of [...this.#remotes.keys()])
      if (!wanted.has(key)) {
        this.#remotes.delete(key);
        this.#unmirror(key);
      }
    for (const key of keys) {
      const next = remote(key);
      if (this.#remotes.get(key) === next) continue;
      this.#remotes.set(key, next);
      this.#unmirror(key);
      if (this.#holds > 0) this.#mirror(key);
    }
    this.#emit();
  }

  // hold mirrors every machine's history until the returned release.
  hold(): () => void {
    if (this.#holds++ === 0) for (const key of this.#remotes.keys()) this.#mirror(key);
    let held = true;
    return () => {
      if (!held) return;
      held = false;
      if (--this.#holds > 0) return;
      for (const key of [...this.#mirrors.keys()]) this.#unmirror(key);
      this.#emit();
    };
  }

  // ask searches what was said on each machine of keys, within project if
  // given, each answering for itself.
  ask(
    keys: readonly string[],
    text: string,
    project = "",
    publish?: (answer: MachineAnswer) => void,
    signal?: AbortSignal,
    ms = 8000,
  ): Promise<MachineAnswer[]> {
    // The completion promise is for single-machine consumers. Publish each
    // answer independently, including failures and timeouts.
    return Promise.all(
      keys.map(async (key): Promise<MachineAnswer> => {
        const remote = this.#remotes.get(key);
        let answer: MachineAnswer;
        try {
          if (!remote) throw new Error("This machine is not in the Network.");
          const out = await readWithin((sig) => search(withSignal(remote, sig), text, 0, project), {
            signal,
            ms,
          });
          answer = { key, out };
        } catch (error) {
          answer = { key, error };
        }
        if (remote !== this.#remotes.get(key))
          answer = { key, error: new Error("The connection changed.") };
        if (!signal?.aborted) publish?.(answer);
        return answer;
      }),
    );
  }

  close() {
    for (const key of [...this.#mirrors.keys()]) this.#unmirror(key);
    this.#remotes.clear();
    this.#emit();
  }

  #mirror(key: string) {
    const remote = this.#remotes.get(key);
    if (!remote || this.#mirrors.has(key)) return;
    this.#mirrors.set(
      key,
      this.decoding.follow(remote, HISTORY, decodePastSession, ({ list }) => {
        this.#read.set(key, list);
        this.#emit();
      }),
    );
  }

  #unmirror(key: string) {
    this.#mirrors.get(key)?.close();
    this.#mirrors.delete(key);
    this.#read.delete(key);
  }

  #emit() {
    this.history = new Map(this.#read);
    for (const listener of this.#listeners) listener(this.history);
  }
}
