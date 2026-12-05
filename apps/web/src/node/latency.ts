import { useSyncExternalStore } from "react";

// Latency holds each Node's round-trip time apart from the Nodes snapshot,
// so a changing RTT renders only what shows it.
export class Latency {
  readonly #rtt = new Map<string, number>();
  readonly #listeners = new Set<() => void>();

  rtt = (key: string): number => this.#rtt.get(key) ?? 0;

  subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };

  // set records rtts by Node key, dropping Nodes it does not name, and
  // tells listeners only if something changed.
  set(rtts: Map<string, number>): void {
    let changed = rtts.size !== this.#rtt.size;
    for (const [key, rtt] of rtts) if (this.#rtt.get(key) !== rtt) changed = true;
    if (!changed) return;
    this.#rtt.clear();
    for (const [key, rtt] of rtts) this.#rtt.set(key, rtt);
    for (const listener of this.#listeners) listener();
  }
}

// useRtt is a Node's round-trip time in milliseconds, 0 while unknown.
export function useRtt(latency: Latency, key: string): number {
  return useSyncExternalStore(latency.subscribe, () => latency.rtt(key));
}

// rttText says a round-trip time as the app shows it, a whole millisecond
// at least.
export const rttText = (rtt: number): string => `${Math.max(1, Math.round(rtt))} ms`;
