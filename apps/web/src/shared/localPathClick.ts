// What a press on a local Node's file path does in the macOS desktop app:
// open it in Vandra's preview panel, or show it in Finder.
export const localPathActions = ["preview", "finder"] as const;
export type LocalPathAction = (typeof localPathActions)[number];

export interface LocalPathClick {
  readonly action: LocalPathAction;
  set(action: LocalPathAction): void;
  subscribe(listener: () => void): () => void;
}

const key = "vandra.localPathAction";

function parse(raw: string | null | undefined): LocalPathAction {
  return raw === "finder" ? "finder" : "preview";
}

export function createLocalPathClick(store?: Pick<Storage, "getItem" | "setItem">): LocalPathClick {
  let action = parse(store?.getItem(key));
  const listeners = new Set<() => void>();
  return {
    get action() {
      return action;
    },
    set(next) {
      action = next;
      try {
        store?.setItem(key, next);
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

export const localPathClick = createLocalPathClick(globalThis.localStorage);
