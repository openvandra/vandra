import { indexedDBDeviceStore, KeptDevice } from "@openvandra/keywire/nodekit";
import { DOMAIN } from "@vandra/app";
import { forgetDrafts } from "../sessions/drafts.ts";
import { saveFlow } from "../sessions/flow.ts";
import { migrateLegacyDevice } from "./legacyDevice.ts";
import { letGoHeldLogs } from "./logCache.ts";
import { letGoHeldMirrors } from "./mirrorCache.ts";
import { LOG_TIMES, LOGS, MIRROR_TIMES, MIRRORS, OUTBOX, transaction } from "./storage.ts";

// Device is keywire's kept identity; loadDevice opens this browser's single device.
export type Device = KeptDevice;
export const deviceStore = indexedDBDeviceStore("vandra-device");
export const loadDevice = async (): Promise<Device | undefined> => {
  await migrateLegacyDevice(deviceStore, nodeURL);
  return KeptDevice.open(deviceStore, Date.now(), DOMAIN);
};

export async function clearDeviceCaches(): Promise<void> {
  saveFlow(null);
  forgetDrafts();
  try {
    localStorage.removeItem("vandra.lastSeen");
  } catch {
    // Storage unavailable.
  }
  letGoHeldLogs();
  letGoHeldMirrors();
  await transaction([MIRRORS, MIRROR_TIMES, LOGS, LOG_TIMES, OUTBOX], "readwrite", (tx) => {
    for (const name of [MIRROR_TIMES, LOGS, LOG_TIMES, OUTBOX]) tx.objectStore(name).clear();
    return tx.objectStore(MIRRORS).clear();
  });
}
export function nodeURL(): string {
  return `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/ws`;
}
export const publicKeyHex = (device: Device): string =>
  Array.from(device.keypair.publicKey, (b) => b.toString(16).padStart(2, "0")).join("");
