import type { RowChanges } from "@openvandra/keywire/state";

// The mirror has already checked versions and reconciled resets. Keep
// exactly its current rows, in insertion order, including across epochs.
export function mirroredRows<T>(
  decode: (data: Uint8Array, id: string) => T,
  publish: (rows: T[]) => void,
) {
  const rows = new Map<string, T>();
  return ({ upserted, removed }: RowChanges) => {
    if (!upserted.length && !removed.length) return;
    for (const id of removed) rows.delete(id);
    for (const row of upserted) rows.set(row.id, decode(row.data, row.id));
    publish([...rows.values()]);
  };
}
