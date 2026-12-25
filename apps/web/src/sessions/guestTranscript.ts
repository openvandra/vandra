import type { LogRange, Remote } from "@openvandra/keywire/state";
import { type Item, type QueuedMessage, type Session, SessionState, type Turn } from "@vandra/app";
import { conversation } from "./model.ts";
import { rows } from "./turns.ts";

export const guestTranscriptLimit = 4000;
const limit = guestTranscriptLimit;
export interface GuestTranscript {
  entries: Uint8Array[];
  base: bigint;
  epoch: Uint8Array;
}

export function appendGuestTranscript(view: GuestTranscript, batch: Uint8Array[]): GuestTranscript {
  const entries = [...view.entries, ...batch];
  const removed = Math.max(0, entries.length - limit);
  return { ...view, entries: entries.slice(removed), base: view.base + BigInt(removed) };
}

export function prependGuestTranscript(view: GuestTranscript, earlier: LogRange): GuestTranscript {
  const added = earlier.entries.slice(-Math.max(0, limit - view.entries.length));
  if (view.entries.length >= limit) return view;
  return { ...view, base: view.base - BigInt(added.length), entries: [...added, ...view.entries] };
}

export class GuestTranscriptStore {
  #snapshot: GuestTranscript = { entries: [], base: 0n, epoch: new Uint8Array() };
  #listeners = new Set<() => void>();
  #log: ReturnType<Remote["log"]>;
  #loading = false;
  constructor(
    private readonly client: Remote,
    private readonly name: string,
  ) {
    this.#log = client.log(
      name,
      {
        reset: (base, epoch) => this.#set({ entries: [], base, epoch }),
        entries: (_, batch) => this.#set(appendGuestTranscript(this.#snapshot, batch)),
      },
      { tail: 400 },
    );
  }
  snapshot = () => this.#snapshot;
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  };
  async earlier() {
    const view = this.#snapshot;
    if (!view.base || view.entries.length >= limit || this.#loading) return;
    this.#loading = true;
    try {
      const earlier = await this.client.readLog(
        this.name,
        view.epoch,
        view.base,
        Math.min(200, limit - view.entries.length),
      );
      if (this.#snapshot === view && earlier.entries.length)
        this.#set(prependGuestTranscript(view, earlier));
    } finally {
      this.#loading = false;
    }
  }
  close() {
    this.#log.close();
    this.#listeners.clear();
  }
  #set(view: GuestTranscript) {
    this.#snapshot = view;
    for (const listener of this.#listeners) listener();
  }
}

export function guestConversationRows(
  transcript: Item[],
  live: Item[],
  session: Session,
  starting: QueuedMessage | undefined,
  base: bigint,
  epoch: Uint8Array,
  records: Turn[] = [],
) {
  // Running alone cannot identify which visible turn is active. Until there
  // is live output or a pending prompt, keep completed transcript turns done.
  const shown = live.length || starting ? session : { ...session, state: SessionState.IDLE };
  return rows(conversation(transcript, live, starting?.text ?? ""), shown, records, base, epoch);
}
