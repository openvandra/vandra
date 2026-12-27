import type { DeviceStore, StoredDevice } from "@openvandra/keywire/nodekit";
import { deviceOS } from "./device-os.ts";
import { validateEndpoint } from "./endpoint.ts";
import { IDENTITY_BYTES } from "./identity-limits.ts";

const pairs = Array.from({ length: 256 }, (_, byte) => byte.toString(16).padStart(2, "0"));
const digits = new Uint8Array(128);
for (let i = 0; i < 16; i++) digits[i.toString(16).charCodeAt(0)] = i;

function hex(bytes: Uint8Array) {
  let result = "";
  for (let i = 0; i < bytes.length; i++) result += pairs[bytes[i]];
  return result;
}

function checkedHex(value: unknown, length?: number): string {
  if (
    typeof value !== "string" ||
    value.length % 2 ||
    (length !== undefined && value.length !== length * 2) ||
    !/^[0-9a-f]*$/.test(value)
  )
    throw new Error("Invalid native identity record");
  return value;
}

function readHex(value: string, output: Uint8Array, start = 0) {
  for (let i = 0; i < output.length; i++) {
    const at = (start + i) * 2;
    output[i] = (digits[value.charCodeAt(at)] << 4) | digits[value.charCodeAt(at + 1)];
  }
}

function key(value: unknown) {
  const result = new Uint8Array(32);
  readHex(checkedHex(value, 32), result);
  return result;
}

function endpoint(url: unknown) {
  if (typeof url !== "string" || url.length > 2048)
    throw new Error("Invalid native identity record");
  // A relay-paired device finds its Node through its signed roster.
  if (url) validateEndpoint(url, deviceOS());
  return url;
}

// Share one time budget across the roster, including a single large record.
const batch = 8192;
function rosterBudget() {
  let start = performance.now();
  return () => {
    if (performance.now() - start < 8) return;
    return new Promise<void>((resolve) =>
      setTimeout(() => {
        start = performance.now();
        resolve();
      }, 0),
    );
  };
}

async function encode(device: StoredDevice, records: Uint8Array[]): Promise<string> {
  if (device.sealed.kind !== "raw-v1" || device.signer)
    throw new Error("Unsupported native identity format");
  const { privateKey, publicKey } = device.sealed;
  if ([privateKey, publicKey, device.network, device.node].some((part) => part.length !== 32))
    throw new Error("Invalid native identity record");
  const data = {
    version: 1,
    privateKey: hex(privateKey),
    publicKey: hex(publicKey),
    network: hex(device.network),
    node: hex(device.node),
    url: endpoint(device.url),
    records: [] as string[],
  };
  // Count the UTF-8 header, hex digits, quotes and commas before expansion.
  let size =
    new TextEncoder().encode(JSON.stringify(data)).length + Math.max(0, records.length - 1);
  for (const record of records) {
    size += record.length * 2 + 2;
    if (size > IDENTITY_BYTES) throw new Error("Identity record exceeds limit");
  }
  // Keep the bytes we checked across yields to the event loop.
  const snapshot = records.map((record) => record.slice());
  const budget = rosterBudget();
  for (const record of snapshot) {
    const chunks: string[] = [];
    for (let at = 0; at < record.length; at += batch) {
      chunks.push(hex(record.subarray(at, at + batch)));
      const pause = budget();
      if (pause) await pause;
    }
    data.records.push(chunks.join(""));
  }
  return JSON.stringify(data);
}

function parse(value: string) {
  if (value.length > IDENTITY_BYTES || new TextEncoder().encode(value).length > IDENTITY_BYTES)
    throw new Error("Identity record exceeds limit");
  let data: Record<string, unknown> | null = null;
  try {
    const parsed: unknown = JSON.parse(value);
    if (typeof parsed === "object" && parsed !== null && !Array.isArray(parsed))
      data = parsed as Record<string, unknown>;
  } catch {
    throw new Error("Invalid native identity record");
  }
  if (data?.version !== 1 || !Array.isArray(data.records))
    throw new Error("Invalid native identity record");
  const device: StoredDevice = {
    sealed: {
      kind: "raw-v1",
      privateKey: key(data.privateKey),
      publicKey: key(data.publicKey),
    },
    network: key(data.network),
    node: key(data.node),
    url: endpoint(data.url),
  };
  return { device, records: data.records.map((record: unknown) => checkedHex(record)) };
}

async function decode(value: string) {
  const { device, records } = parse(value);
  const budget = rosterBudget();
  const decoded: Uint8Array[] = [];
  for (const record of records) {
    const output = new Uint8Array(record.length / 2);
    for (let at = 0; at < output.length; at += batch) {
      readHex(record, output.subarray(at, at + batch), at);
      const pause = budget();
      if (pause) await pause;
    }
    decoded.push(output);
  }
  return { device, records: decoded };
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
    save: (device, records) => run(async () => save(await encode(device, records))),
    saveRecords: (records) =>
      run(async () => {
        // Never put a late roster onto a replacement device.
        if (observed === undefined) observed = (await identity.load()) ?? "";
        if (!observed) throw new Error("Native identity is missing");
        await save(await encode(parse(observed).device, records));
      }),
    clear: () =>
      run(async () => {
        await identity.delete(observed ?? "");
        observed = "";
      }),
  };
}
