// Per-agent default permission level for manually started conversations on
// this device. An agent omitted here follows the latest conversation as before.
export interface AgentPermissions {
  readonly all: Readonly<Record<string, string>>;
  readonly saveError: boolean;
  get(agent: string): string;
  set(agent: string, permission: string): boolean;
  subscribe(listener: () => void): () => void;
}

const storageKey = "vandra.agentDefaultPermissions";

function parseStored(raw: string | null | undefined): Record<string, string> {
  if (!raw) return {};
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const out: Record<string, string> = {};
    for (const [agent, value] of Object.entries(parsed)) {
      if (typeof value === "string" && value !== "") out[agent] = value;
    }
    return out;
  } catch {
    return {};
  }
}

function readStored(
  store?: Pick<Storage, "getItem">,
  fallback?: Readonly<Record<string, string>>,
): Record<string, string> {
  if (!store) return { ...fallback };
  try {
    return parseStored(store.getItem(storageKey));
  } catch {
    return { ...fallback };
  }
}

function sameRecord(a: Readonly<Record<string, string>>, b: Readonly<Record<string, string>>) {
  const keys = Object.keys(a);
  if (keys.length !== Object.keys(b).length) return false;
  return keys.every((k) => a[k] === b[k]);
}

function defaultStorage(): Pick<Storage, "getItem" | "setItem"> | undefined {
  try {
    return globalThis.localStorage;
  } catch {
    return undefined;
  }
}

type StorageEventLike = {
  key: string | null;
  newValue?: string | null;
  storageArea?: unknown;
};

type StorageEventTarget = {
  addEventListener(type: "storage", listener: (e: StorageEventLike) => void): void;
  removeEventListener(type: "storage", listener: (e: StorageEventLike) => void): void;
};

function defaultEvents(): StorageEventTarget | undefined {
  if (
    typeof globalThis.addEventListener === "function" &&
    typeof globalThis.removeEventListener === "function"
  ) {
    return globalThis as unknown as StorageEventTarget;
  }
  return undefined;
}

export function createAgentPermissions(
  store?: Pick<Storage, "getItem" | "setItem">,
  events?: StorageEventTarget,
): AgentPermissions {
  let values: Readonly<Record<string, string>> = readStored(store, {});
  let saveError = false;
  // Unsaved local overrides ("" means cleared) survive subsequent reads and
  // subscriptions when getItem succeeds but setItem throws, until a write commits.
  const unsaved = new Map<string, string>();
  const applyUnsaved = (base: Record<string, string>) => {
    for (const [agent, permission] of unsaved) {
      if (permission) {
        base[agent] = permission;
      } else {
        delete base[agent];
      }
    }
    return base;
  };
  const readCurrent = () => applyUnsaved(readStored(store, values));
  const listeners = new Set<() => void>();
  const notify = () => {
    for (const listener of listeners) listener();
  };
  const onStorage = (e: StorageEventLike) => {
    if (e.key !== null && e.key !== storageKey) return;
    if (e.storageArea && store && e.storageArea !== store) return;
    // Always read current storage rather than applying a potentially delayed
    // event's older newValue over a newer write from this tab.
    const latest = store
      ? readCurrent()
      : e.key === storageKey && e.newValue !== undefined
        ? applyUnsaved(parseStored(e.newValue))
        : readCurrent();
    if (sameRecord(values, latest)) return;
    values = latest;
    notify();
  };
  return {
    get all() {
      return values;
    },
    get saveError() {
      return saveError;
    },
    get(agent) {
      return values[agent] ?? "";
    },
    set(agent, permission) {
      unsaved.set(agent, permission);
      // Merge against the latest stored values so another tab's edits are never overwritten.
      values = readCurrent();
      let saved = false;
      if (store) {
        try {
          store.setItem(storageKey, JSON.stringify(values));
          unsaved.clear();
          saved = true;
        } catch {
          // Keep unsaved overrides for this page until storage becomes writable.
        }
      }
      saveError = !saved;
      notify();
      return saved;
    },
    subscribe(listener) {
      if (listeners.size === 0) {
        const latest = readCurrent();
        if (!sameRecord(values, latest)) values = latest;
        events?.addEventListener("storage", onStorage);
      }
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          events?.removeEventListener("storage", onStorage);
        }
      };
    },
  };
}

export const agentPermissions = createAgentPermissions(defaultStorage(), defaultEvents());
