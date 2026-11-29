import { vi } from "vitest";

// Keep requests asynchronous and clone values at the IndexedDB boundary.
export function storage(version = 0) {
  const stores = new Map<string, Map<IDBValidKey, unknown>>();
  if (version === 1) stores.set("device", new Map([["self", { oldKey: true }]]));
  if (version >= 2) {
    stores.set("device", new Map());
    stores.set("roster", new Map());
  }
  if (version >= 3) stores.set("anonymous", new Map());
  if (version >= 4)
    for (const name of ["mirrors", "logs", "logTimes", "outbox"]) stores.set(name, new Map());
  let abort = false;
  let failPut = false;
  const makeDB = (stores: Map<string, Map<IDBValidKey, unknown>>) => ({
    get objectStoreNames() {
      return Object.assign([...stores.keys()], { contains: (name: string) => stores.has(name) });
    },
    createObjectStore: (name: string) => stores.set(name, new Map()),
    deleteObjectStore: (name: string) => stores.delete(name),
    close: vi.fn(),
    transaction: () => {
      const pending = structuredClone(stores);
      let aborted = false;
      let cursors = 0;
      const tx = {
        error: null,
        abort: () => {
          aborted = true;
        },
        objectStore: (name: string) => {
          const store = pending.get(name)!;
          return {
            openCursor: () => {
              cursors++;
              const entries = [...store.entries()];
              let index = 0;
              const request = {} as IDBRequest;
              const advance = () =>
                queueMicrotask(() => {
                  const entry = entries[index++];
                  if (!entry) cursors--;
                  Object.assign(request, {
                    result: entry
                      ? {
                          value: structuredClone(entry[1]),
                          update: (value: unknown) => store.set(entry[0], structuredClone(value)),
                          continue: advance,
                        }
                      : null,
                  });
                  request.onsuccess?.({} as Event);
                });
              advance();
              return request;
            },
            get: (key: IDBValidKey) => result(store.get(key)),
            getAll: () => {
              const request = result([...store.values()]);
              queueMicrotask(() => request.onsuccess?.({} as Event));
              return request;
            },
            getAllKeys: () => result([...store.keys()]),
            delete: (key: IDBValidKey) => {
              store.delete(key);
              return result(undefined);
            },
            clear: () => {
              store.clear();
              return result(undefined);
            },
            put: (value: unknown, key: IDBValidKey) => {
              if (failPut && name === "device")
                throw new DOMException("Cannot clone key", "DataCloneError");
              pending.get(name)!.set(key, structuredClone(value));
              return result(key);
            },
          };
        },
        oncomplete: undefined as (() => void) | undefined,
        onabort: undefined as (() => void) | undefined,
      };
      const complete = () => {
        if (cursors > 0 && !abort && !aborted) {
          queueMicrotask(complete);
          return;
        }
        if (abort || aborted) {
          tx.onabort?.();
          return;
        }
        stores.clear();
        for (const [name, store] of pending) stores.set(name, store);
        tx.oncomplete?.();
      };
      queueMicrotask(() => queueMicrotask(complete));
      return tx;
    },
  });
  const databases = new Map([["vandra", { db: makeDB(stores), version }]]);
  const open = vi.fn((name: string, next: number) => {
    let entry = databases.get(name);
    if (!entry) {
      entry = { db: makeDB(new Map()), version: 0 };
      databases.set(name, entry);
    }
    const { db } = entry;
    let upgrade: ReturnType<typeof db.transaction> | undefined;
    const request = {
      result: db,
      get transaction() {
        upgrade ??= db.transaction();
        return upgrade;
      },
    } as unknown as IDBOpenDBRequest;
    queueMicrotask(() => {
      if (entry.version < next) {
        request.onupgradeneeded?.({ oldVersion: entry.version } as IDBVersionChangeEvent);
        entry.version = next;
      }
      const success = () => request.onsuccess?.({ target: request } as unknown as Event);
      if (upgrade) upgrade.oncomplete = success;
      else success();
    });
    return request;
  });
  vi.stubGlobal("indexedDB", { open });
  return {
    stores,
    open,
    abort: () => {
      abort = true;
    },
    failPut: () => {
      failPut = true;
    },
  };
}

function result(value: unknown) {
  return { result: structuredClone(value) } as IDBRequest;
}
