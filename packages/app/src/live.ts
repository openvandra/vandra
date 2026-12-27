import { fromBinary } from "@bufbuild/protobuf";
import type { LogSubscription, Remote } from "@openvandra/keywire/state";
import { type Item, LiveEntrySchema } from "./gen/vandra/app/v1/app_pb.ts";

export const liveLog = (session: string) => `live-log/${session}`;

// LiveItems folds a live log, read in order from its start, into the items
// being written: each whole entry adds or replaces one, each append grows
// one's text, each drop removes one.
export class LiveItems {
  #items = new Map<
    string,
    { item: Item; bytes: number; append?: ((delta: string) => void) | undefined }
  >();
  #revision = 0;

  // A native renderer can own an append-only text buffer. By default readers
  // keep immutable snapshots, including for each appended piece.
  constructor(private readonly buffer?: (item: Item) => ((delta: string) => void) | undefined) {}

  get revision() {
    return this.#revision;
  }

  get size() {
    return this.#items.size;
  }

  reset(): void {
    this.#revision++;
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
          this.#revision++;
          const bytes = utf8Length(textOf(item));
          this.#items.set(item.id, { item, bytes, append: this.buffer?.(item) });
          break;
        }
        case "append": {
          const { id, from, text } = change.value;
          const held = this.#items.get(id);
          if (!held || BigInt(held.bytes) !== from) return false;
          if (held.append) {
            held.append(text);
            held.bytes += utf8Length(text);
            break;
          }
          const grown = withText(held.item, text);
          if (!grown) return false;
          this.#revision++;
          this.#items.set(id, { item: grown, bytes: held.bytes + utf8Length(text) });
          break;
        }
        case "drop":
          this.#revision++;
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
  if (k.case === "toolResult") return k.value.output;
  return k.case === "agent" || k.case === "reasoning" ? k.value.text : "";
}

// withText is item with more added to its text, if it is one with text
// or a running tool's output.
function withText(item: Item, more: string): Item | undefined {
  const k = item.kind;
  if (k.case === "agent")
    return { ...item, kind: { case: "agent", value: { ...k.value, text: k.value.text + more } } };
  if (k.case === "reasoning")
    return {
      ...item,
      kind: { case: "reasoning", value: { ...k.value, text: k.value.text + more } },
    };
  if (k.case === "toolResult" && k.value.running)
    return {
      ...item,
      kind: { case: "toolResult", value: { ...k.value, output: k.value.output + more } },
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

// Resubscribes paces following a live log again, after what came did not
// follow on or the Node refused it: each time later, up to maxMs, and from
// firstMs again after a quiet minute.
export class Resubscribes {
  #failed = 0;
  #last = Number.NEGATIVE_INFINITY;
  constructor(
    readonly firstMs = 500,
    readonly maxMs = 30_000,
    readonly quietMs = 60_000,
    readonly now = () => Date.now(),
  ) {}

  // failed returns how long to wait before following again.
  failed(): number {
    const t = this.now();
    if (t - this.#last >= this.quietMs) this.#failed = 0;
    this.#last = t;
    this.#failed++;
    return Math.min(this.maxMs, this.firstMs * 2 ** (this.#failed - 1));
  }
}

// lookMs spaces looking whether the Node refused the log: a refusal is
// told to the subscription, which says nothing of it.
const lookMs = 1000;

// followLive follows live log name, giving items each time they change.
// What does not follow on from what is held, or a refusal, as "full" from
// a Node that follows too much live already, is followed again from the
// start a while later, with no items meanwhile: the transcript still
// brings each item once written. It returns what stops following.
export function followLive(
  client: Pick<Remote, "log">,
  name: string,
  items: (items: Item[]) => void,
): () => void {
  const live = new LiveItems();
  const again = new Resubscribes();
  let sub: LogSubscription | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const followAgain = () => {
    sub?.close();
    sub = undefined;
    live.reset();
    items([]);
    timer = setTimeout(follow, again.failed());
  };
  const follow = () => {
    live.reset();
    sub = client.log(name, {
      reset: () => {
        live.reset();
        items([]);
      },
      entries: (_offset, entries) => {
        if (live.apply(entries)) items(live.items());
        else followAgain();
      },
    });
  };
  const looking = setInterval(() => {
    if (sub?.error) followAgain();
  }, lookMs);
  follow();
  return () => {
    clearInterval(looking);
    clearTimeout(timer);
    sub?.close();
  };
}
