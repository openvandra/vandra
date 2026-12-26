import type { MirrorCopy } from "@openvandra/keywire/state";
import { Held } from "./held.ts";
import { MIRROR_TIMES, MIRRORS, transaction } from "./storage.ts";

// A Node's collections are kept by its key and the collection's name.
const keyOf = (node: string, collection: string) => `${node}/${collection}`;

// loadMirrors is what was last kept of node's collections, by name. What
// cannot be read is left out: the mirror then starts from nothing.
export async function loadMirrors(
  node: string,
  collections: readonly string[],
): Promise<Map<string, MirrorCopy>> {
  const out = new Map<string, MirrorCopy>();
  try {
    const copies = await Promise.all(
      collections.map(
        (c) =>
          transaction([MIRRORS], "readonly", (tx) =>
            tx.objectStore(MIRRORS).get(keyOf(node, c)),
          ) as Promise<MirrorCopy | undefined>,
      ),
    );
    collections.forEach((c, i) => {
      const copy = copies[i];
      if (copy) out.set(c, copy);
    });
  } catch {
    // Storage this browser will not open: nothing kept.
  }
  return out;
}

// saveMirror keeps copy as node's collection.
export async function saveMirror(node: string, collection: string, copy: MirrorCopy) {
  try {
    await transaction([MIRRORS], "readwrite", (tx) =>
      tx.objectStore(MIRRORS).put(copy, keyOf(node, collection)),
    );
  } catch {
    // Not kept this time; the next change tries again.
  }
}

// maxViewCopies bounds the collections views keep, the least lately shown
// let go first; maxHeldBytes what this page holds of them in memory.
const maxViewCopies = 160;
const maxHeldBytes = 16 << 20;

const held = new Held<MirrorCopy>(maxViewCopies, maxHeldBytes, (copy) =>
  copy.rows.reduce((n, r) => n + r.id.length + r.data.length, 0),
);

// letGoHeldMirrors lets go of every collection this page holds.
export const letGoHeldMirrors = () => held.clear();

// heldMirror is what this page last showed of node's collection.
export const heldMirror = (node: string, collection: string): MirrorCopy | undefined =>
  held.get(keyOf(node, collection));

// loadMirror is what this page holds of node's collection, or else what
// storage keeps.
export async function loadMirror(node: string, collection: string) {
  const h = heldMirror(node, collection);
  if (h) return h;
  return (await loadMirrors(node, [collection])).get(collection);
}

// keepMirror holds copy at once and keeps it in storage as node's
// collection shown by a view, letting the least lately shown go beyond
// maxViewCopies.
export async function keepMirror(
  node: string,
  collection: string,
  copy: MirrorCopy,
  now = Date.now(),
): Promise<void> {
  const key = keyOf(node, collection);
  held.set(key, copy);
  try {
    const keys = await transaction([MIRROR_TIMES], "readonly", (tx) =>
      tx.objectStore(MIRROR_TIMES).getAllKeys(),
    );
    const ats = (await transaction([MIRROR_TIMES], "readonly", (tx) =>
      tx.objectStore(MIRROR_TIMES).getAll(),
    )) as number[];
    const gone = keys
      .map((k, i) => ({ k: String(k), at: ats[i] ?? 0 }))
      .filter(({ k }) => k !== key)
      .sort((a, b) => b.at - a.at)
      .slice(maxViewCopies - 1)
      .map(({ k }) => k);
    await transaction([MIRRORS, MIRROR_TIMES], "readwrite", (tx) => {
      for (const k of gone) {
        tx.objectStore(MIRRORS).delete(k);
        tx.objectStore(MIRROR_TIMES).delete(k);
      }
      tx.objectStore(MIRRORS).put(copy, key);
      return tx.objectStore(MIRROR_TIMES).put(now, key);
    });
  } catch {
    // Not kept this time; the next change tries again.
  }
}
