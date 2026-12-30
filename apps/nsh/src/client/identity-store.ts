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

// Check both elapsed time and row count, including records with no bytes.
const batch = 8192;
function rosterBudget() {
  let start = performance.now();
  let rows = 0;
  return (count = 0) => {
    rows += count;
    if (rows < 1024 && performance.now() - start < 8) return;
    return new Promise<void>((resolve) =>
      setTimeout(() => {
        start = performance.now();
        rows = 0;
        resolve();
      }, 0),
    );
  };
}

// Freeze the array and its mutable bytes before any await, including the
// initial read in saveRecords. Empty records need no per-record allocation.
async function snapshot(records: Uint8Array[]) {
  const budget = rosterBudget();
  let size = Math.max(0, 3 * records.length - 1); // Quotes and commas.
  if (size > IDENTITY_BYTES) throw new Error("Identity record exceeds limit");
  const empty = new Uint8Array(0);
  const copy = records.map((record) => {
    if (!record.length) return empty;
    size += record.length * 2;
    if (size > IDENTITY_BYTES) throw new Error("Identity record exceeds limit");
    return record.slice();
  });
  // Charge the entire capture at the first point where yielding is safe.
  const pause = budget(copy.length);
  if (pause) await pause;
  return { records: copy, size, budget };
}

function header(device: StoredDevice) {
  if (device.sealed.kind !== "raw-v1" || device.signer)
    throw new Error("Unsupported native identity format");
  const { privateKey, publicKey } = device.sealed;
  if ([privateKey, publicKey, device.network, device.node].some((part) => part.length !== 32))
    throw new Error("Invalid native identity record");
  return {
    version: 1,
    privateKey: hex(privateKey),
    publicKey: hex(publicKey),
    network: hex(device.network),
    node: hex(device.node),
    url: endpoint(device.url),
    records: [] as string[],
  };
}

async function encode(
  data: ReturnType<typeof header>,
  roster: Awaited<ReturnType<typeof snapshot>>,
) {
  const { records, size, budget } = roster;
  if (new TextEncoder().encode(JSON.stringify(data)).length + size > IDENTITY_BYTES)
    throw new Error("Identity record exceeds limit");
  for (const record of records) {
    if (record.length <= batch) data.records.push(hex(record));
    else {
      const chunks: string[] = [];
      for (let at = 0; at < record.length; at += batch) {
        chunks.push(hex(record.subarray(at, at + batch)));
        const pause = budget();
        if (pause) await pause;
      }
      data.records.push(chunks.join(""));
    }
    const pause = budget(1);
    if (pause) await pause;
  }
  return JSON.stringify(data);
}

async function decode(value: string, keepRecords = true) {
  const budget = rosterBudget();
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
  const decoded: Uint8Array[] = [];
  for (const raw of data.records) {
    const record = checkedHex(raw);
    if (keepRecords) {
      const output = new Uint8Array(record.length / 2);
      for (let at = 0; at < output.length; at += batch) {
        readHex(record, output.subarray(at, at + batch), at);
        const pause = budget();
        if (pause) await pause;
      }
      decoded.push(output);
    }
    const pause = budget(1);
    if (pause) await pause;
  }
  return { device, records: decoded };
}

/** A shell-owned, bounded identity record; never general-purpose JS Storage. */
export interface IdentityStore {
  load(): Promise<string | null>;
  save(value: string, expected?: string): Promise<void>;
  delete(expected?: string): Promise<void>;
}

export type PairingStore = DeviceStore & { clear(ownKey?: string): Promise<void> };

export function identityDeviceStore(identity: IdentityStore): PairingStore {
  let busy = false;
  let revision = 0;
  const run = async <T>(operation: () => Promise<T>): Promise<T> => {
    if (busy) throw new Error("Identity store is busy");
    busy = true;
    revision++;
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
    if (busy) throw new Error("Identity store is busy");
    const reading = ++revision;
    const value = await identity.load();
    if (reading !== revision) throw new Error("Identity changed while reading");
    try {
      const saved = value === null ? undefined : await decode(value);
      if (reading !== revision) throw new Error("Identity changed while reading");
      return saved;
    } finally {
      // A corrupt record can still be cleared if it has not been replaced.
      if (reading === revision) observed = value ?? "";
    }
  };
  const save = async (device: StoredDevice | undefined, records: Uint8Array[]) => {
    let data = device && header(device);
    const roster = await snapshot(records);
    if (!data) {
      // Never put a late roster onto a replacement device.
      if (observed === undefined) observed = (await identity.load()) ?? "";
      if (!observed) throw new Error("Native identity is missing");
      data = header((await decode(observed, false)).device);
    }
    const value = await encode(data, roster);
    await identity.save(value, observed ?? "");
    observed = value;
  };
  return {
    load,
    save: (device, records) => run(() => save(device, records)),
    saveRecords: (records) => run(() => save(undefined, records)),
    clear: (ownKey?: string) =>
      run(async () => {
        if (ownKey) {
          const saved = observed && (await decode(observed, false));
          if (!saved || hex(saved.device.sealed.publicKey) !== ownKey)
            throw new Error("The saved pairing changed. The Network was not forgotten.");
        }
        await identity.delete(observed ?? "");
        observed = "";
      }),
  };
}
