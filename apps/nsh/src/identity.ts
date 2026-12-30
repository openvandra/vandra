import { platform } from "nsh";
import { IdentityFile } from "vandra-keychain";
import {
  type IdentityStore,
  identityDeviceStore,
  type PairingStore,
} from "./client/identity-store.ts";
import { keychainIdentityStore } from "./client/keychain-store.ts";

/** directory names a test's own; the app's records are in its private one. */
export function fileIdentityStore(account = "primary", directory?: string): IdentityStore {
  return {
    load: () => IdentityFile.read(account, directory),
    save: (value, expected) => IdentityFile.write(account, value, directory, expected),
    delete: (expected) => IdentityFile.remove(account, directory, expected),
  };
}
// identityBackend is where pairings live: a private file on every system;
// the keychain only when VANDRA_NATIVE_IDENTITY_STORE=keychain asks for it,
// since a development host's new signature makes it ask again each build.
export function identityBackend(configured: string): "file" | "keychain" {
  const backend = configured || "file";
  if (backend !== "file" && backend !== "keychain")
    throw new Error("VANDRA_NATIVE_IDENTITY_STORE must be file or keychain");
  return backend;
}
export async function shellRecordStore(account: string): Promise<IdentityStore> {
  // Android has no keychain backend to ask for.
  if (platform.os === "android") return fileIdentityStore(account);
  const configured = await IdentityFile.backend();
  if (identityBackend(configured) === "keychain") return keychainIdentityStore(account);
  return fileIdentityStore(account);
}

export function shellIdentityStore(account = "primary"): PairingStore {
  // Cache only a successful backend choice. A failed or stalled lookup
  // must not poison subsequent attempts, and writers share one lock.
  let ready: PairingStore | undefined;
  const store = async () => {
    if (ready) return ready;
    const identity = await shellRecordStore(account);
    ready ??= identityDeviceStore(identity);
    return ready;
  };
  return {
    load: async () => (await store()).load(),
    save: async (...args) => (await store()).save(...args),
    saveRecords: async (records: Uint8Array[]) => (await store()).saveRecords(records),
    clear: async (ownKey?: string) => (await store()).clear(ownKey),
  };
}
