// Whether Enter sends a message or starts a new line, chosen in this
// browser. It sends until set otherwise, on touch screens too.
export interface EnterKey {
  readonly sends: boolean;
  set(sends: boolean): void;
  subscribe(listener: () => void): () => void;
}

const key = "vandra.enterSends";

export function enterKey(store?: Pick<Storage, "getItem" | "setItem">): EnterKey {
  let sends = store?.getItem(key) !== "false";
  const listeners = new Set<() => void>();
  return {
    get sends() {
      return sends;
    },
    set(next) {
      sends = next;
      try {
        store?.setItem(key, String(next));
      } catch {
        // The choice holds for this page when storage is unavailable.
      }
      for (const l of listeners) l();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

export const enterSends = enterKey(globalThis.localStorage);
