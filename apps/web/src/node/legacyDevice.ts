// Remove this migration before the first public release.
import type { SealedKeypair } from "@openvandra/keywire";
import type { DeviceStore } from "@openvandra/keywire/nodekit";
import { transaction } from "./storage.ts";

interface LegacyDevice {
  sealed: SealedKeypair;
  network: Uint8Array<ArrayBuffer>;
  node: Uint8Array<ArrayBuffer>;
  url?: string;
  credentials: Uint8Array[];
}

export async function migrateLegacyDevice(store: DeviceStore, defaultURL: () => string) {
  const old = (await transaction(["device"], "readonly", (tx) =>
    tx.objectStore("device").get("self"),
  )) as LegacyDevice | undefined;
  if (!old) return;
  if (!(await store.load())) {
    const records = (await transaction(["roster"], "readonly", (tx) =>
      tx.objectStore("roster").getAll(),
    )) as Uint8Array[];
    await store.save(
      { sealed: old.sealed, network: old.network, node: old.node, url: old.url ?? defaultURL() },
      records.length ? records : old.credentials,
    );
  }
  // The destination commits first. Retrying after interruption never replaces
  // a newer identity, and forgetting it cannot resurrect the old one.
  await transaction(["device", "roster"], "readwrite", (tx) => {
    tx.objectStore("roster").clear();
    return tx.objectStore("device").clear();
  });
}

export function upgradeLegacyStorage(req: IDBOpenDBRequest, oldVersion: number) {
  const db = req.result;
  for (const name of [
    "device",
    "roster",
    "anonymous",
    "outbox",
    "mirrors",
    "mirrorTimes",
    "logs",
    "logTimes",
  ]) {
    if (!db.objectStoreNames.contains(name)) db.createObjectStore(name);
  }
  if (oldVersion === 0 || oldVersion >= 5) return;
  // Protocol cursors changed; mirrors and logs can be fetched again.
  for (const name of ["mirrors", "logs", "logTimes"]) req.transaction!.objectStore(name).clear();
  const cursor = req.transaction!.objectStore("outbox").openCursor();
  cursor.onsuccess = () => {
    const row = cursor.result;
    if (!row) return;
    // Old outcomes were discarded. An unanswered send may already have been
    // accepted, so keep its text for a person to retry, without auto replay.
    row.update({
      ...row.value,
      sinceMs: row.value.atMs,
      rejected:
        row.value.rejected ?? "Saved before upgrade; check the session before sending again",
    });
    row.continue();
  };
}
