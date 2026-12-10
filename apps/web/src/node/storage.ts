import { upgradeLegacyStorage } from "./legacyDevice.ts";

const DB = "vandra";
export const ANONYMOUS = "anonymous";
// MIRRORS keeps each Node's collections as last caught up, to show while
// it cannot be reached.
export const MIRRORS = "mirrors";
// MIRROR_TIMES says when each collection a view kept in MIRRORS was last
// shown, to let the oldest go; a Node's own collections are not in it.
export const MIRROR_TIMES = "mirrorTimes";
// LOGS keeps the latest entries of logs lately read, and LOG_TIMES when
// each was, to let the oldest go.
export const LOGS = "logs";
export const LOG_TIMES = "logTimes";
// OUTBOX keeps the commands the user wrote until a Node answers them.
export const OUTBOX = "outbox";

function open(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    // 8 gives a database made at 6 or 7 back the old device stores, which
    // the migration of a device kept before keywire reads.
    const req = indexedDB.open(DB, 8);
    req.onupgradeneeded = (event) => upgradeLegacyStorage(req, event.oldVersion);
    req.onsuccess = () => {
      req.result.onversionchange = () => req.result.close();
      resolve(req.result);
    };
    req.onerror = () => reject(req.error);
    // Another tab holding the database open at an older version would
    // leave this waiting for as long as that tab stays.
    req.onblocked = () => reject(new Error("Device storage is held by another tab"));
  });
}

// Resolve writes only after the transaction commits, so storage failures can retry.
export async function transaction<T>(
  stores: string[],
  mode: IDBTransactionMode,
  run: (tx: IDBTransaction) => IDBRequest<T>,
): Promise<T> {
  const db = await open();
  try {
    return await new Promise<T>((resolve, reject) => {
      const tx = db.transaction(stores, mode);
      let req: IDBRequest<T>;
      try {
        req = run(tx);
      } catch (error) {
        tx.abort();
        reject(error);
        return;
      }
      tx.oncomplete = () => resolve(req.result);
      tx.onabort = () => reject(tx.error ?? new Error("Device storage transaction aborted"));
    });
  } finally {
    db.close();
  }
}
