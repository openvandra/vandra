import { Storage } from "nsh";
import { Outbox, type Unsent } from "./outbox.ts";
import { beingStored, storeLast, storingNodes } from "./outbox-storing.ts";
import { STORE_TIMEOUT_MS, TimeoutError, within } from "./timeout.ts";

export const outboxStorageKey = (ownKey: string, nodeKey: string) => `outbox:${ownKey}:${nodeKey}`;

// Retry timed-out reads with the normal backoff, but never poll a refused write.
export class RemovalWriteError extends Error {}

export type RecoverRemoved = {
  current: () => boolean;
  save: (texts: ReadonlyMap<string, string>, signal?: AbortSignal) => Promise<boolean>;
};
type Removal = { messages: [string, string][] };
type Queued = { id: string; text: string; drop: () => void };
type Recovery = RecoverRemoved & { queued: Queued[] };

// The device key belongs to one Network. Membership and text commit together.
const indexKey = (ownKey: string) => `removals:${ownKey}`;
const read = (key: string, signal?: AbortSignal) =>
  within(() => Storage.getItem(key), {
    signal,
    ms: signal ? 0 : STORE_TIMEOUT_MS,
    message: "Saved messages could not be read in time. Retrying.",
  });

function decodeRemoval(value: Removal): Removal {
  if (
    !Array.isArray(value?.messages) ||
    !value.messages.every(
      (pair) =>
        Array.isArray(pair) &&
        pair.length === 2 &&
        typeof pair[0] === "string" &&
        typeof pair[1] === "string",
    )
  ) {
    throw new Error("Invalid removed messages.");
  }
  return { messages: value.messages };
}

async function loadIndex(ownKey: string, signal?: AbortSignal) {
  const key = indexKey(ownKey);
  const raw = await read(key, signal).catch((error) => {
    if (signal) throw error;
    return read(key);
  });
  return parseIndex(raw);
}

function parseIndex(raw: string | null) {
  const entries: Record<string, Removal> = raw === null ? {} : JSON.parse(raw);
  if (!entries || typeof entries !== "object" || Array.isArray(entries)) {
    throw new Error("Invalid removed messages.");
  }
  return entries;
}

// An empty value acknowledges the ID even if another copy is still pending.
function mergeMessages(texts: Map<string, string>, record?: Removal) {
  for (const [id, text] of record?.messages ?? []) {
    if (texts.get(id) !== "") texts.set(id, text);
  }
}

// Serialize only the shared index mutation. Draft and outbox I/O stay per Node.
function updateIndex(
  ownKey: string,
  node: string,
  value?: Removal,
  signal?: AbortSignal,
  options: { check?: () => void; merge?: boolean } = {},
) {
  const key = indexKey(ownKey);
  const before = beingStored(key);
  const update = async () => {
    await before;
    const entries = await loadIndex(ownKey, signal);
    options.check?.();
    if (options.merge && value && entries[node] !== undefined) {
      const messages = new Map(decodeRemoval(entries[node]).messages);
      mergeMessages(messages, value);
      value.messages = [...messages];
    }
    if (value) entries[node] = value;
    else delete entries[node];
    if (Object.keys(entries).length) await Storage.setItem(key, JSON.stringify(entries));
    else await Storage.removeItem(key);
  };
  const work = update();
  void storeLast(
    key,
    work.catch(() => {}),
  );
  return work;
}

// A short marker fences replay but cannot store the queue. Keep it frozen
// until either the index or the recovered draft contains the text.
const unwritten = new Map<string, { record: Removal; queued: Queued[] }>();

function savedRemoval(raw: string | null): Removal | undefined {
  if (!raw?.startsWith("{")) return;
  const row = JSON.parse(raw);
  if (
    typeof row?.removed === "string" &&
    row.removed.length === 26 &&
    typeof row.text === "string"
  ) {
    return { messages: [[row.removed, row.text]] };
  }
  return decodeRemoval(row);
}

function collect(raw: string | null, queued: Queued[], last: Unsent[] = []) {
  const messages = new Map<string, string>();
  for (const row of Outbox.saved(raw)) {
    messages.set(row.sentId ?? row.id, row.status === "accepted" ? "" : row.text);
  }
  for (const { id, text } of queued) if (!messages.has(id)) messages.set(id, text);
  // Acceptance by the closing writer overrides even a stale pending disk copy.
  for (const row of last) {
    messages.set(row.sentId ?? row.id, row.status === "accepted" ? "" : row.text);
  }
  return messages;
}

async function checkpoint(
  ownKey: string,
  node: string,
  record: Removal,
  queued: Queued[],
  canReplace: boolean,
  mode: string | null | undefined,
  purge: boolean,
  signal?: AbortSignal,
) {
  const key = outboxStorageKey(ownKey, node);
  const write = () => updateIndex(ownKey, node, record, signal, { merge: !purge });
  try {
    await write().catch((error) => {
      if (signal?.aborted) throw error;
      return write();
    });
  } catch (error) {
    if (signal?.aborted) throw error;
    // Fence replay even if the shared index cannot be written. Never overwrite
    // an unreadable outbox that might contain additional text.
    unwritten.set(key, { record, queued });
    const replaced =
      canReplace &&
      (await Storage.setItem(key, JSON.stringify(record)).then(
        () => true,
        () => false,
      ));
    if (!purge && replaced) return "backup";
    if (!purge && mode === "1") return "marker";
    // An unreadable marker may already discard the entire old outbox.
    if (!replaced && (mode === null || (purge && mode !== "discard"))) {
      try {
        await Storage.setItem(`removed:${key}`, purge ? "discard" : "1");
        if (!purge) return "marker";
      } catch {
        // If no write works, deletion is the last durable way to stop replay.
        if (canReplace) await Storage.removeItem(key).catch(() => {});
      }
    }
    throw new RemovalWriteError("Removed messages could not be saved on this device.");
  }
  return "index";
}

export async function readOutbox(
  ownKey: string,
  node: string,
  recovery?: RecoverRemoved,
  signal?: AbortSignal,
  removing?: { queued: Queued[]; last?: Unsent[] },
) {
  const key = outboxStorageKey(ownKey, node);
  const marker = `removed:${key}`;
  const held = unwritten.get(key);
  const queued = [...(held?.queued ?? []), ...(removing?.queued ?? [])];
  let stored: Removal | undefined;
  let indexRead = false;
  let mode: string | null | undefined;
  let failure: unknown;
  let backup: Removal | undefined;
  let texts: Map<string, string>;
  const purge = !!removing && !recovery;
  try {
    const [index, flag] = await Promise.allSettled([
      loadIndex(ownKey, signal),
      read(marker, signal),
    ]);
    if (flag.status === "fulfilled") mode = flag.value;
    if (index.status === "rejected") throw index.reason;
    const entry = index.value[node];
    if (entry !== undefined) stored = decodeRemoval(entry);
    indexRead = true;
    if (flag.status === "rejected") throw flag.reason;
    if (mode !== null && mode !== "1" && mode !== "discard") {
      throw new Error("Invalid outbox removal marker.");
    }
    // The public marker covers the old outbox only, never a later local queue.
    const raw = mode === "discard" ? null : await read(key, signal);
    backup = savedRemoval(raw);
    if (!removing && !held && !stored && !backup && mode === null) return raw;
    texts = collect(backup ? null : raw, queued, removing?.last);
  } catch (error) {
    if (!removing || signal?.aborted) throw error;
    failure = error;
    texts = collect(null, queued, removing.last);
    // A reconnect may have no other copy of the queue saved by the previous writer.
    // With the marker unread too, only the merging checkpoint below fences replay.
    if (
      mode !== undefined &&
      !indexRead &&
      !purge &&
      !texts.size &&
      !held?.record.messages.length
    ) {
      if (mode === null) await Storage.setItem(marker, "1");
      throw error;
    }
    // Without the old IDs, even a successful checkpoint cannot fence the disk copy.
    if (purge && mode !== "discard") {
      await Storage.setItem(marker, "discard");
      mode = "discard";
    }
  }
  mergeMessages(texts, backup);
  mergeMessages(texts, stored);
  mergeMessages(texts, held?.record);
  if (purge) {
    for (const id of texts.keys()) texts.set(id, "");
  }
  const record: Removal = { messages: [...texts] };
  const release = () => {
    unwritten.delete(key);
    for (const row of queued) row.drop();
  };
  let markerOnly = false;
  if (removing || held || !stored) {
    const canReplace = !failure && !backup && mode !== "discard";
    const saved = await checkpoint(ownKey, node, record, queued, canReplace, mode, purge, signal);
    texts = new Map(record.messages);
    markerOnly = saved === "marker";
    if (!markerOnly) release();
  }
  if (failure && !purge) throw failure;
  if (signal?.aborted) throw signal.reason;
  for (const [id, text] of texts) if (!text) texts.delete(id);
  const saved = recovery ? await recovery.save(texts, signal) : !texts.size;
  if (!saved) throw new RemovalWriteError("Earlier messages could not be saved to drafts.");
  // A closing client may finish its current write, but cannot start the next one.
  const check = () => {
    if (signal?.aborted) throw signal.reason;
    if (recovery && !recovery.current()) throw new RemovalWriteError("The Network was closed.");
  };
  check();
  if (markerOnly) release();
  try {
    await Storage.removeItem(key);
    check();
    await Storage.removeItem(marker);
    await updateIndex(ownKey, node, undefined, signal, { check });
  } catch {
    check();
    // Once the draft is durable it may be sent or deleted before cleanup retries.
    if (texts.size) {
      for (const pair of record.messages) pair[1] = "";
      await updateIndex(ownKey, node, record, signal, { check }).catch(() => {});
    }
    throw new RemovalWriteError("Earlier messages could not be cleared.");
  }
  return null;
}

// Register before yielding, behind the closing writer and ahead of readmission.
export async function clearOutboxStorage(ownKey: string, node: string, recover?: Recovery) {
  if (!ownKey || !node) return;
  const key = outboxStorageKey(ownKey, node);
  const run = async () => {
    const last = await beingStored(key);
    await readOutbox(ownKey, node, recover, undefined, {
      queued: recover?.queued ?? [],
      last,
    });
  };
  const work = run();
  void storeLast(
    key,
    work.catch(() => {}),
    () => [],
  );
  try {
    await work;
  } catch (error) {
    if (recover) throw error;
    console.warn("The forgotten Node's messages could not be cleared.");
  }
}

// A revoked or expired device can be opened again with the same public key.
// Only discovery must finish before attaching. Each outbox waits for its own writer.
const discoveries = new Map<string, Promise<void>>();
export function discoveringOutboxes(ownKey: string, signal?: AbortSignal) {
  const listing = discoveries.get(ownKey);
  if (!listing) return;
  return within(listing, { signal, ms: STORE_TIMEOUT_MS }).catch((error) => {
    if (!(error instanceof TimeoutError)) throw error;
    if (discoveries.get(ownKey) === listing) discoveries.delete(ownKey);
  });
}

export async function discardOutboxes(ownKey: string, known: Iterable<string>) {
  const prefix = outboxStorageKey(ownKey, "");
  const nodes = new Set<string>();
  const jobs: Promise<void>[] = [];
  const clear = (node: string) => {
    if (nodes.has(node)) return;
    nodes.add(node);
    jobs.push(clearOutboxStorage(ownKey, node));
  };
  for (const node of known) clear(node);
  for (const node of storingNodes(prefix)) clear(node);
  for (const key of unwritten.keys()) if (key.startsWith(prefix)) clear(key.slice(prefix.length));

  const indexed = async () => {
    const key = indexKey(ownKey);
    const raw = await Storage.getItem(key).catch(() => Storage.getItem(key));
    if (discoveries.get(ownKey) !== discovery) return;
    for (const node of Object.keys(parseIndex(raw))) clear(node);
  };
  const legacy = async () => {
    const storage = Storage as typeof Storage & {
      getAllKeys?: () => Promise<string[]>;
      keys?: () => Promise<string[]>;
    };
    const list = storage.getAllKeys ?? storage.keys;
    if (!list) return;
    const keys = await list.call(storage);
    if (discoveries.get(ownKey) !== discovery) return;
    for (const key of keys) {
      const name = key.replace(/^removed:/, "");
      if (name.startsWith(prefix)) clear(name.slice(prefix.length));
    }
  };
  const discovery: Promise<void> = Promise.allSettled([indexed(), legacy()]).then((results) => {
    if (discoveries.get(ownKey) === discovery) discoveries.delete(ownKey);
    if (results.some((result) => result.status === "rejected")) {
      console.warn("Some saved messages could not be listed.");
    }
  });
  discoveries.set(ownKey, discovery);
  await within(
    discovery.then(() => Promise.all(jobs)),
    "Message cleanup is still finishing.",
  ).catch(() => {});
}
