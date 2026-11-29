import { fromBinary } from "@bufbuild/protobuf";
import { type Item, LiveEntrySchema } from "./gen/vandra/app/v1/app_pb.ts";

export const liveLog = (session: string) => `live-log/${session}`;

// LiveItems folds a live log, read in order from its start, into the items
// being written: each whole entry adds or replaces one, each append grows
// one's text, each drop removes one.
export class LiveItems {
  #items = new Map<string, { item: Item; bytes: number }>();

  reset(): void {
    this.#items.clear();
  }

  // apply folds entries in; false says one did not follow on from what is
  // held, and the log must be read again from its start.
  apply(entries: Uint8Array[]): boolean {
    for (const data of entries) {
      const change = fromBinary(LiveEntrySchema, data).change;
      switch (change.case) {
        case "whole": {
          const item = change.value;
          this.#items.set(item.id, { item, bytes: utf8Length(textOf(item)) });
          break;
        }
        case "append": {
          const { id, from, text } = change.value;
          const held = this.#items.get(id);
          const grown = held && BigInt(held.bytes) === from ? withText(held.item, text) : undefined;
          if (!held || !grown) return false;
          this.#items.set(id, { item: grown, bytes: held.bytes + utf8Length(text) });
          break;
        }
        case "drop":
          this.#items.delete(change.value);
          break;
      }
    }
    return true;
  }

  items(): Item[] {
    return Array.from(this.#items.values(), (h) => h.item);
  }
}

function textOf(item: Item): string {
  const k = item.kind;
  return k.case === "agent" || k.case === "reasoning" ? k.value.text : "";
}

// withText is item with more added to its text, if it is one with text.
function withText(item: Item, more: string): Item | undefined {
  const k = item.kind;
  if (k.case === "agent")
    return { ...item, kind: { case: "agent", value: { ...k.value, text: k.value.text + more } } };
  if (k.case === "reasoning")
    return {
      ...item,
      kind: { case: "reasoning", value: { ...k.value, text: k.value.text + more } },
    };
  return undefined;
}

// utf8Length counts the UTF-8 bytes of s without encoding it.
export function utf8Length(s: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x80) n += 1;
    else if (c < 0x800) n += 2;
    else if (c >= 0xd800 && c <= 0xdbff && i + 1 < s.length) {
      const d = s.charCodeAt(i + 1);
      if (d >= 0xdc00 && d <= 0xdfff) {
        n += 4;
        i++;
      } else n += 3;
    } else n += 3;
  }
  return n;
}

// Resubscribes paces following a live log again after what came did not
// follow on: each time later, and after max times with no quiet minute
// between them not at all, the items then followed whole from the Node's
// rows.
export class Resubscribes {
  #failed = 0;
  #last = Number.NEGATIVE_INFINITY;
  constructor(
    readonly max = 3,
    readonly firstMs = 500,
    readonly quietMs = 60_000,
    readonly now = () => Date.now(),
  ) {}

  // failed returns how long to wait before following again, or undefined
  // to follow the rows instead.
  failed(): number | undefined {
    const t = this.now();
    if (t - this.#last >= this.quietMs) this.#failed = 0;
    this.#last = t;
    this.#failed++;
    if (this.#failed >= this.max) return undefined;
    return this.firstMs * 2 ** (this.#failed - 1);
  }
}

// Resets counts how often a live log starts its reader over before the
// reader has caught up: a log whose checkpoints come faster than a slow
// link brings one never shows all its items, and after max such starts in
// a row its items are followed whole from the Node's rows instead.
export class Resets {
  #unsynced = 0;
  constructor(readonly max = 3) {}

  // reset says the reader starts over; false to follow the rows instead.
  reset(): boolean {
    this.#unsynced++;
    return this.#unsynced < this.max;
  }

  // synced says the reader caught up with the log.
  synced(): void {
    this.#unsynced = 0;
  }
}
