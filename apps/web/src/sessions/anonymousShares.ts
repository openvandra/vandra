import { openKeypair, type SealedKeypair } from "@openvandra/keywire";
import type { Shared } from "@vandra/app";
import { ANONYMOUS, transaction } from "../node/storage.ts";
import { shareId } from "./guestModel.ts";

export const anonymousShareLimit = 64;
export class AnonymousShareLimitError extends Error {
  constructor() {
    super("This browser already keeps 64 shares");
  }
}
export interface AnonymousShare {
  shared: Shared;
  name: string;
  sealed: SealedKeypair;
}

export const anonymousShares = (): Promise<AnonymousShare[]> =>
  transaction([ANONYMOUS], "readonly", (tx) => tx.objectStore(ANONYMOUS).getAll());

export async function loadAnonymousShare(id: string) {
  const saved: AnonymousShare | undefined = await transaction([ANONYMOUS], "readonly", (tx) =>
    tx.objectStore(ANONYMOUS).get(id),
  );
  if (!saved) return undefined;
  return { ...saved, identity: { keypair: await openKeypair(saved.sealed) } };
}

// One bounded value per share, its key sealed as the device's is: wrapped
// where the page has WebCrypto, kept as is on plain HTTP.
// Count and write in one transaction so concurrent tabs cannot exceed the limit.
export async function saveAnonymousShare(
  shared: Shared,
  name: string,
  keys: { sealed: SealedKeypair },
) {
  let full = false;
  try {
    await transaction([ANONYMOUS], "readwrite", (tx) => {
      const store = tx.objectStore(ANONYMOUS);
      const existing = store.getAll() as IDBRequest<AnonymousShare[]>;
      existing.onsuccess = () => {
        const id = shareId(shared.id);
        if (
          existing.result.length >= anonymousShareLimit &&
          !existing.result.some((s) => shareId(s.shared.id) === id)
        ) {
          full = true;
          tx.abort();
          return;
        }
        store.put({ shared, name, sealed: keys.sealed } satisfies AnonymousShare, id);
      };
      return existing;
    });
  } catch (error) {
    if (full) throw new AnonymousShareLimitError();
    throw error;
  }
}

export async function removeAnonymousShare(id: string) {
  await transaction([ANONYMOUS], "readwrite", (tx) => tx.objectStore(ANONYMOUS).delete(id));
}
