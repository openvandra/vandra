import {
  memoryStore,
  StateFull,
  type Store,
  type StoreChange,
  type StoredRow,
} from "@openvandra/keywire/state";
import { Storage } from "nsh";

// A bounded snapshot proves the string-storage boundary, not crash durability.
const MAX_BYTES = 256 * 1024;
export async function snapshotStore(place: string): Promise<Store> {
  const key = `state:${place}`;
  let closed = false;
  let busy = false;
  const assertOpen = () => {
    if (closed) throw new Error("store closed");
  };
  async function read(): Promise<StoreChange[]> {
    const text = await Storage.getItem(key);
    if (!text) return [];
    if (new TextEncoder().encode(text).length > MAX_BYTES)
      throw new StateFull("snapshot too large");
    const parsed: unknown = JSON.parse(text, (_, value) => {
      if (value && typeof value === "object" && "$bytes" in value) {
        if (
          !Array.isArray(value.$bytes) ||
          !value.$bytes.every(
            (v: unknown) => Number.isInteger(v) && Number(v) >= 0 && Number(v) <= 255,
          )
        )
          throw new Error("invalid bytes");
        return Uint8Array.from(value.$bytes);
      }
      return value;
    });
    if (!Array.isArray(parsed)) throw new Error("invalid snapshot");
    return parsed;
  }
  return {
    async load(collection, maxEntries, maxBytes) {
      assertOpen();
      const memory = memoryStore();
      try {
        await memory.write(await read());
        return await memory.load(collection, maxEntries, maxBytes);
      } finally {
        await memory.close();
      }
    },
    async write(changes) {
      assertOpen();
      if (busy) throw new Error("snapshot write already pending");
      if (changes.length > 1024) throw new StateFull("too many changes");
      let inputBytes = 0;
      for (const change of changes) {
        inputBytes += change.collection?.length ?? 0;
        if ("put" in change)
          inputBytes +=
            (change.put?.id?.length ?? 0) +
            (change.put?.data?.length ?? 0) +
            (change.put?.stamp?.writer?.length ?? 0);
        if ("purge" in change) inputBytes += change.purge?.length ?? 0;
        if (inputBytes > MAX_BYTES) throw new StateFull("changes too large");
      }
      busy = true;
      const memory = memoryStore();
      try {
        const previous = await read();
        await memory.write(previous);
        await memory.write(changes);
        const names = new Set([...previous, ...changes].map((c) => c.collection));
        const snapshot: { collection: string; put: StoredRow }[] = [];
        for (const collection of names) {
          for (const put of await memory.load(collection, 1024, MAX_BYTES))
            snapshot.push({ collection, put });
        }
        const text = JSON.stringify(snapshot, (_, value) =>
          value instanceof Uint8Array ? { $bytes: Array.from(value) } : value,
        );
        if (new TextEncoder().encode(text).length > MAX_BYTES)
          throw new StateFull("snapshot too large");
        await Storage.setItem(key, text);
      } finally {
        await memory.close();
        busy = false;
      }
    },
    async close() {
      closed = true;
    },
  };
}
