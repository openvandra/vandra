import type { DeviceStore, StoredDevice } from "@openvandra/keywire/nodekit";
import { deviceOS } from "./device-os.ts";
import { validateEndpoint } from "./endpoint.ts";
import { IDENTITY_BYTES } from "./identity-limits.ts";

const digits = "0123456789abcdef";
function hex(bytes: Uint8Array) {
  const chunks: string[] = [];
  for (let start = 0; start < bytes.length; start += 4096) {
    let chunk = "";
    for (let i = start; i < Math.min(start + 4096, bytes.length); i++)
      chunk += digits[bytes[i] >> 4] + digits[bytes[i] & 15];
    chunks.push(chunk);
  }
  return chunks.join("");
}
function bytes(value: unknown, length?: number) {
  if (
    typeof value !== "string" ||
    value.length % 2 ||
    !/^[0-9a-f]*$/.test(value) ||
    (length !== undefined && value.length !== length * 2)
  )
    throw new Error("Invalid native identity record");
  const result = new Uint8Array(value.length / 2);
  for (let i = 0; i < result.length; i++)
    result[i] = Number.parseInt(value.slice(i * 2, i * 2 + 2), 16);
  return result;
}

function encode(device: StoredDevice, records: Uint8Array[]): string {
  if (device.sealed.kind !== "raw-v1" || device.signer)
    throw new Error("Unsupported native identity format");
  const value = JSON.stringify({
    version: 1,
    privateKey: hex(device.sealed.privateKey),
    publicKey: hex(device.sealed.publicKey),
    network: hex(device.network),
    node: hex(device.node),
    url: device.url,
    records: records.map(hex),
  });
  decode(value);
  return value;
}

function decode(value: string): { device: StoredDevice; records: Uint8Array[] } {
  if (new TextEncoder().encode(value).length > IDENTITY_BYTES)
    throw new Error("Identity record exceeds limit");
  let data: Record<string, unknown> | null = null;
  try {
    const parsed: unknown = JSON.parse(value);
    if (typeof parsed === "object" && parsed !== null && !Array.isArray(parsed))
      data = parsed as Record<string, unknown>;
  } catch {
    throw new Error("Invalid native identity record");
  }
  if (
    data?.version !== 1 ||
    typeof data.url !== "string" ||
    data.url.length > 2048 ||
    !Array.isArray(data.records)
  )
    throw new Error("Invalid native identity record");
  // A relay-paired device finds its Node through its signed roster.
  if (data.url) validateEndpoint(data.url, deviceOS());
  const records = data.records.map((record: unknown) => bytes(record));
  return {
    device: {
      sealed: {
        kind: "raw-v1",
        privateKey: bytes(data.privateKey, 32),
        publicKey: bytes(data.publicKey, 32),
      },
      network: bytes(data.network, 32),
      node: bytes(data.node, 32),
      url: data.url,
    },
    records,
  };
}

/** A shell-owned, bounded identity record; never general-purpose JS Storage. */
export interface IdentityStore {
  load(): Promise<string | null>;
  save(value: string, expected?: string): Promise<void>;
  delete(expected?: string): Promise<void>;
}

export function identityDeviceStore(identity: IdentityStore): DeviceStore {
  let busy = false;
  const run = async <T>(operation: () => Promise<T>): Promise<T> => {
    if (busy) throw new Error("Identity store is busy");
    busy = true;
    try {
      return await operation();
    } finally {
      busy = false;
    }
  };
  // Native writes compare the exact last observation under the same lock
  // as the mutation. An empty string means that no record existed.
  let observed: string | undefined;
  const load = async () => {
    const value = await identity.load();
    observed = value ?? "";
    return value === null ? undefined : decode(value);
  };
  const save = async (value: string) => {
    await identity.save(value, observed ?? "");
    observed = value;
  };
  return {
    load: () => run(load),
    save: (device, records) => run(() => save(encode(device, records))),
    saveRecords: (records) =>
      run(async () => {
        // Never put a late roster onto a replacement device.
        if (observed === undefined) await load();
        if (!observed) throw new Error("Native identity is missing");
        await save(encode(decode(observed).device, records));
      }),
    clear: () =>
      run(async () => {
        await identity.delete(observed ?? "");
        observed = "";
      }),
  };
}
