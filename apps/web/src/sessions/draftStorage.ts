const prefix = "vandra.draft:";
const maxStored = 64;
export const maxStoredBytes = 256 << 10;
const utf8 = new TextEncoder();
const epochKey = "vandra.draft-device";
let generation: string = crypto.randomUUID();
function epoch(): string {
  try {
    let value = localStorage.getItem(epochKey);
    if (!value) {
      value = crypto.randomUUID();
      localStorage.setItem(epochKey, value);
    }
    return value;
  } catch {
    return generation;
  }
}
generation = epoch();

type MemoryRevision = {
  token: string;
  valid: boolean;
  // Shared by every mount; only storage reads and accepted writes advance it.
  confirmed: string | null;
  pending?: Writing | undefined;
  clear?: { text: string; base: string | null; revision: string } | undefined;
};
const revisions = new Map<string, MemoryRevision>();
function memoryRevision(key: string): MemoryRevision {
  let memory = revisions.get(key);
  if (!memory) {
    memory = { token: crypto.randomUUID(), valid: true, confirmed: revision(key) };
    revisions.set(key, memory);
    if (revisions.size > maxStored) {
      const oldest = revisions.keys().next().value!;
      revisions.get(oldest)!.valid = false;
      revisions.delete(oldest);
    }
  }
  return memory;
}
export type Owner = {
  memory: MemoryRevision;
  epoch: string;
  token: string;
  claim: boolean;
};
type Wanted = {
  owner: Owner;
  guard: string | null;
  revision: string;
  text: string;
  fresh: boolean;
  cleared: boolean;
};
type Writing = {
  wanted?: Wanted | undefined;
  controller: AbortController;
  task?: Promise<void> | undefined;
};
const maxPending = 32;
const writing = new Map<string, Writing>();

export function draftOwner(key?: string, fresh = false): Owner {
  const confirmed = key ? revision(key) : null;
  const memory: MemoryRevision = key
    ? memoryRevision(key)
    : { token: crypto.randomUUID(), valid: true, confirmed };
  if (memory.confirmed !== confirmed) {
    memory.confirmed = confirmed;
    if (!memory.pending?.wanted?.fresh) {
      memory.token = crypto.randomUUID();
      memory.clear = undefined;
    }
  }
  return {
    epoch: generation,
    memory,
    token: fresh ? crypto.randomUUID() : memory.token,
    claim: fresh,
  };
}
export const sameDevice = (owner: Owner) => owner.epoch === epoch();
const locallyCurrent = (owner: Owner) =>
  sameDevice(owner) && owner.memory.valid && owner.memory.token === owner.token;
export const pendingText = (key: string): string | undefined => {
  const wanted = revisions.get(key)?.pending?.wanted;
  return wanted && sameDevice(wanted.owner) && (wanted.fresh || locallyCurrent(wanted.owner))
    ? wanted.text
    : revisions.get(key)?.clear?.text;
};
export function current(key: string, owner: Owner): boolean {
  const pending = owner.memory.pending?.wanted;
  return (
    locallyCurrent(owner) &&
    (owner.memory.clear !== undefined ||
      (pending ? pending.owner.token === owner.token : revision(key) === owner.memory.confirmed))
  );
}

// There is one latest intent and one lock request per key. The lock is shared
// across keys too, so quota eviction cannot race another box's write.
export function persist(
  key: string,
  owner: Owner,
  content: { ms: number; value?: unknown; blobs?: unknown },
  fresh = false,
  cleared = false,
  source = owner,
): void {
  if (!sameDevice(owner) || (!fresh && !current(key, source))) return;
  owner.memory.token = owner.token;
  const entry = owner.memory.pending;
  const previous = entry?.wanted;
  // Coalescing changes content, never the storage-confirmed guard.
  const target =
    fresh || cleared
      ? crypto.randomUUID()
      : (previous?.revision ?? owner.memory.confirmed ?? crypto.randomUUID());
  const serialized = JSON.stringify({ ...content, revision: target });
  const text =
    utf8.encode(serialized).byteLength <= maxStoredBytes
      ? serialized
      : JSON.stringify({ ms: content.ms, revision: target });
  const wanted: Wanted = {
    owner,
    text,
    revision: target,
    cleared,
    guard: previous ? previous.guard : source.memory.confirmed,
    fresh: fresh || previous?.fresh === true,
  };
  if (!globalThis.navigator?.locks) {
    install(wanted);
    return;
  }
  if (entry) entry.wanted = wanted;
  else {
    if (writing.size >= maxPending) {
      const oldest =
        [...writing].find(([, entry]) => entry.wanted && !entry.wanted.cleared)?.[0] ??
        writing.keys().next().value!;
      const dropped = writing.get(oldest)!;
      writing.delete(oldest);
      if (dropped.wanted?.cleared) removeClear(oldest, dropped.wanted);
      if (dropped.wanted) dropped.wanted.owner.memory.pending = undefined;
      dropped.wanted = undefined;
      dropped.controller.abort();
    }
    owner.memory.pending = { wanted, controller: new AbortController() };
    writing.set(key, owner.memory.pending);
  }
  start(key);
}
function install(wanted: Wanted): void {
  wanted.owner.memory.clear = wanted.cleared
    ? { text: wanted.text, base: wanted.guard, revision: wanted.revision }
    : undefined;
}

function reject(key: string, { owner }: Wanted): void {
  owner.memory.valid = false;
  owner.memory.clear = undefined;
  if (revisions.get(key) === owner.memory) revisions.delete(key);
}
// Overflow may discard content, but must not leave a sent draft on disk.
function removeClear(key: string, wanted: Wanted): void {
  if (!sameDevice(wanted.owner) || (!wanted.fresh && !locallyCurrent(wanted.owner))) return;
  try {
    if (!wanted.fresh && revision(key) !== wanted.guard) {
      reject(key, wanted);
      return;
    }
    install(wanted);
    localStorage.removeItem(storageKey(key));
    wanted.owner.memory.confirmed = null;
  } catch {
    // The local invalidation still holds if storage refuses the removal.
  }
}

function start(key: string): void {
  const entry = writing.get(key)!;
  if (entry.task) return;
  let written: Wanted | undefined;
  entry.task = Promise.resolve()
    .then(() =>
      entry.controller.signal.aborted
        ? undefined
        : navigator.locks.request("vandra-drafts", { signal: entry.controller.signal }, () => {
            written = entry.wanted;
            if (!written) return;
            const { owner, guard, text, fresh } = written;
            if (!sameDevice(owner) || (!fresh && !locallyCurrent(owner))) return;
            if (!fresh && revision(key) !== guard) {
              reject(key, written);
              return;
            }
            install(written);
            write(key, text);
            owner.memory.confirmed = written.revision;
            owner.claim = false;
            // This intent is accepted, so a later intent starts with its own
            // confirmed guard even while this lock request is settling.
            if (entry.wanted === written) entry.wanted = undefined;
          }),
    )
    .catch(() => {
      // Storage or locks may be refused; the draft remains in memory.
      written ??= entry.wanted;
    })
    .finally(() => {
      if (writing.get(key) !== entry) return;
      entry.task = undefined;
      if (entry.wanted && entry.wanted !== written) start(key);
      else {
        if (written) written.owner.memory.pending = undefined;
        writing.delete(key);
      }
    });
}
export async function settled(): Promise<void> {
  while (writing.size) await Promise.all([...writing.values()].map((entry) => entry.task));
}

function revision(key: string): string | null {
  try {
    const value = (JSON.parse(read(key) ?? "null") as { revision?: unknown } | null)?.revision;
    return typeof value === "string" ? value : null;
  } catch {
    return null;
  }
}
const storageKey = (key: string) => `${prefix}${generation}/${key}`;
export const read = (key: string): string | null =>
  generation === epoch() ? localStorage.getItem(storageKey(key)) : null;

export function forgetStoredDrafts(): void {
  generation = crypto.randomUUID();
  for (const memory of revisions.values()) memory.valid = false;
  revisions.clear();
  for (const entry of writing.values()) {
    entry.wanted = undefined;
    entry.controller.abort();
  }
  writing.clear();
  try {
    localStorage.setItem(epochKey, generation);
    for (const key of storedKeys()) localStorage.removeItem(key);
  } catch {
    // The new namespace still isolates the old device when storage is refused.
  }
}

export function write(key: string, text: string) {
  const oldest = storedKeys()
    .filter((k) => k !== storageKey(key))
    .sort((a, b) => storedAt(a) - storedAt(b));
  for (;;) {
    try {
      localStorage.setItem(storageKey(key), text);
      for (const victim of oldest.slice(0, Math.max(0, oldest.length + 1 - maxStored))) {
        localStorage.removeItem(victim);
      }
      return;
    } catch (error) {
      if (
        !(error instanceof DOMException) ||
        !["QuotaExceededError", "NS_ERROR_DOM_QUOTA_REACHED"].includes(error.name)
      )
        throw error;
      const victim = oldest.shift();
      if (!victim) throw error;
      localStorage.removeItem(victim);
    }
  }
}

// storedKeys are the drafts' keys in storage; none where storage is not
// to be had.
function storedKeys(): string[] {
  const keys: string[] = [];
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i);
      if (k?.startsWith(prefix)) keys.push(k);
    }
  } catch {
    return [];
  }
  return keys;
}

function storedAt(k: string): number {
  try {
    const ms = (JSON.parse(localStorage.getItem(k) ?? "null") as { ms?: unknown } | null)?.ms;
    return typeof ms === "number" ? ms : 0;
  } catch {
    return 0;
  }
}
