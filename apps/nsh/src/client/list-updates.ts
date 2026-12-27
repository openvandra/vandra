// A published list is immutable. Keep one batch of replacements, without
// retaining the preceding list or a chain of old snapshots.
type Update<T> = { before: T; after: T };
type Batch = { token: object; from?: object; changes?: Update<unknown>[] };
const batches = new WeakMap<readonly unknown[], Batch>();

export function rememberUpdates<T>(list: T[], previous?: T[], changes?: Update<T>[]) {
  batches.set(list, { token: {}, from: previous && batches.get(previous)?.token, changes });
}

// Skipped frames and synthetic snapshots have no adjacent batch. Identity
// comparison still avoids decoding, sorting or rebuilding unchanged rows.
export function replacements<T>(
  before: readonly T[],
  after: readonly T[],
): Update<T>[] | undefined {
  if (before === after) return [];
  if (before.length !== after.length) return undefined;
  const batch = batches.get(after);
  if (batch?.from && batches.get(before)?.token === batch.from)
    return batch.changes as Update<T>[] | undefined;
  const changes: Update<T>[] = [];
  for (let i = 0; i < after.length; i++) {
    if (before[i] === after[i]) continue;
    if (changes.length === 64) return undefined;
    changes.push({ before: before[i]!, after: after[i]! });
  }
  return changes;
}
