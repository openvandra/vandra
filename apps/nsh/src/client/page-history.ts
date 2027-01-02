import type { NetworkPage } from "./network-settings.ts";

export type Page =
  | "conversations"
  | "new"
  | "machines"
  | "machine"
  | "network"
  | "network-settings"
  | "pair-device"
  | "settings"
  | "archive"
  | "exits"
  | "voice"
  | "project"
  | "sharing"
  | "providers"
  | "provider-console"
  | "plugins"
  | "own-configuration"
  | "usage"
  | "devices"
  | "defaults"
  | "search";
export type Destination = {
  page: Page;
  networkId?: string;
  nodeId?: string;
  session?: string;
  project?: string;
  plugin?: string;
  networkPage?: NetworkPage;
  // search is what the search page looks for.
  search?: string;
};

/** Local navigation only; session state still comes from the Node. */
export class PageHistory {
  #entries: Destination[] = [{ page: "conversations" }];
  #index = 0;
  get back() {
    return this.#index > 0;
  }
  get forward() {
    return this.#index + 1 < this.#entries.length;
  }
  /** Starts over at home, with nothing to go back to. */
  clear(): void {
    this.#entries = [{ page: "conversations" }];
    this.#index = 0;
  }
  push(next: Destination): void {
    if (JSON.stringify(this.#entries[this.#index]) === JSON.stringify(next)) return;
    this.#entries = [...this.#entries.slice(0, this.#index + 1), next].slice(-64);
    this.#index = this.#entries.length - 1;
  }
  /** Changes the current destination in place, as typing a search does: no step back per key. */
  replace(next: Destination): void {
    this.#entries[this.#index] = next;
  }
  move(delta: -1 | 1): Destination | undefined {
    const index = this.#index + delta;
    if (index < 0 || index >= this.#entries.length) return;
    this.#index = index;
    return this.#entries[index];
  }
}
