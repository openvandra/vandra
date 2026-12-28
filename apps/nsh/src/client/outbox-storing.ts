import type { Unsent } from "./outbox.ts";
import { STORE_TIMEOUT_MS, within as sharedWithin } from "./timeout.ts";

/** How long the next connection waits for the one before to store its messages. */
export const STORE_MS = STORE_TIMEOUT_MS;
export const STORING =
  "Earlier messages are still being stored. Messages cannot be sent until they are.";

// By storage key, what closed outboxes are still writing. It outlives their
// connection: whoever reads the key next must see the last write.
const storing = new Map<string, Promise<Unsent[] | undefined>>();

// Forgetting may race the first checkpoint of a Node no longer in the roster.
export function storingNodes(prefix: string) {
  return [...storing.keys()]
    .filter((key) => key.startsWith(prefix))
    .map((key) => key.slice(prefix.length));
}

/** Settles once nothing closed writes key any more, with what is left unsent. */
export const beingStored = (key: string): Promise<Unsent[] | undefined> | undefined =>
  storing.get(key);

/**
 * Has readers of key wait for drained, and for what they waited for already.
 * unsent is asked once stored: a message refused meanwhile is not in it.
 */
export function storeLast(
  key: string,
  drained?: Promise<void>,
  unsent?: () => Unsent[],
): Promise<Unsent[] | undefined> {
  const before = storing.get(key);
  const last = Promise.all([before, drained]).then(([earlier]) => {
    if (storing.get(key) === last) storing.delete(key);
    return unsent ? unsent() : earlier;
  });
  storing.set(key, last);
  return last;
}

/** What work settles with, or a rejection with message when it takes too long. */
export function within<T>(work: Promise<T>, message: string, ms = STORE_MS): Promise<T> {
  return sharedWithin(work, message, ms);
}
