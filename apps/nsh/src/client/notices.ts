import { type Request, type Session, SessionState } from "@vandra/app";
import { type News, newsOf, type Seen, seenOf, slack } from "../shared/news.ts";

export type Permission = "default" | "granted" | "denied" | "unavailable";
/** The conversation a notification is about: its Network, its Node's key and its id. */
export type NoticePlace = { network: string; node: string; session: string };
export type NoticeNode = { key: string; sessions: Session[]; requests: Request[] };

/** What of nsh's Notifications this needs. */
export type NoticeCenter = {
  requestPermission: () => Promise<Permission>;
  show: (notice: { id: string; title: string; body: string }) => Promise<unknown>;
};

export const noticeId = ({ network, node, session }: NoticePlace) =>
  `${network}/${node}/${session}`;
export function noticePlace(id: string): NoticePlace | undefined {
  const parts = id.split("/");
  return parts.length === 3 && parts.every(Boolean)
    ? { network: parts[0]!, node: parts[1]!, session: parts[2]! }
    : undefined;
}

// A name, and nothing that could be a command.
const toolName = /^[\w.:/-]{1,64}$/;

/**
 * A notification may be read by whoever passes the screen: it never carries
 * the command that is asked for, nor an error's words, only that there is one.
 */
export const noticeBody = ({ what, tool }: News, words: (what: News["what"]) => string): string =>
  what === "permission" && tool && toolName.test(tool) ? `${words(what)}: ${tool}` : words(what);

const told = 256;

// Of what is not in the lists: conversations of one Node, and Nodes.
const mostAway = 256;
const mostNodesAway = 64;

// A Node is away for a moment whenever the client changes Nodes or comes back,
// and its lists are empty until they are read again. Only of a turn that ran is
// there something to tell then, so of what is not listed only that stays.
function seenSince(before: Seen, now: Seen): Seen {
  const away = [...before.states]
    .filter(([id, state]) => !now.states.has(id) && state !== SessionState.IDLE)
    .slice(-mostAway);
  return {
    ...now,
    states: new Map([...away, ...now.states]),
    quiet: new Set([...away.map(([id]) => id).filter((id) => before.quiet.has(id)), ...now.quiet]),
  };
}

/** Tells of what the sessions of network's Nodes have come to, each thing once. */
export class Notices {
  #nodes = new Map<string, Seen>();
  // The lists each Node was last seen with: the same ones have nothing new.
  #lists = new Map<string, Pick<NoticeNode, "sessions" | "requests">>();
  // Requests outlive what was seen of them: after a reconnection the same ones
  // come again, and are not news.
  #told = new Set<string>();
  #since: number;
  constructor(
    private network: string,
    private center: NoticeCenter,
    private words: (news: News) => { title: string; body: string },
    now = Date.now(),
  ) {
    this.#since = now + slack;
  }

  /** viewing is the conversation the reader has before them, if any. */
  update(nodes: readonly NoticeNode[], viewing?: Omit<NoticePlace, "network">): void {
    for (const { key, sessions, requests } of nodes) {
      const last = this.#lists.get(key);
      if (last?.sessions === sessions && last.requests === requests && this.#nodes.has(key))
        continue;
      this.#lists.set(key, { sessions, requests });
      const before = this.#nodes.get(key) ?? seenOf([], [], this.#since);
      // One that came before its conversation is told of once that is there too.
      const listed = new Set(sessions.map((session) => session.id));
      const placed = requests.filter((request) => listed.has(request.sessionId));
      this.#nodes.set(key, seenSince(before, seenOf(sessions, placed, this.#since)));
      const fresh = placed.filter((request) => !this.#told.has(`${key}/${request.id}`));
      for (const news of newsOf(before, sessions, fresh)) {
        if (viewing?.node === key && viewing.session === news.session.id) continue;
        const id = noticeId({ network: this.network, node: key, session: news.session.id });
        // Not shown is not an error of the app: the reader may have said no.
        void this.center.show({ id, ...this.words(news) }).catch(() => {});
      }
      for (const request of fresh) this.#tell(`${key}/${request.id}`);
    }
    this.#forget(new Set(nodes.map((node) => node.key)));
  }

  /** How many conversations are kept in mind, those that are gone included. */
  get kept(): number {
    return [...this.#nodes.values()].reduce((sum, seen) => sum + seen.states.size, 0);
  }

  // A Node that is not listed may be back, or was removed.
  #forget(listed: ReadonlySet<string>) {
    const away: string[] = [];
    for (const [key, seen] of this.#nodes) {
      if (listed.has(key)) continue;
      this.#lists.delete(key);
      const left = seenSince(seen, seenOf([], [], this.#since));
      if (left.states.size) {
        this.#nodes.set(key, left);
        away.push(key);
      } else this.#nodes.delete(key);
    }
    for (const key of away.slice(0, -mostNodesAway)) this.#nodes.delete(key);
  }

  #tell(request: string) {
    this.#told.add(request);
    if (this.#told.size > told) this.#told.delete(this.#told.values().next().value!);
  }
}

/** How long a pressed notification may wait to be opened. */
const pressedFor = 30_000;

/**
 * The conversation a pressed notification asks for. The press may be what
 * starts the app or brings it back, so it waits until client is settled; of
 * several only the last one counts. It is given up once the reader goes
 * somewhere of their own accord, or when it took too long: the app must not
 * jump away from what they are at. Kept outside of any client: the one that
 * is there when the app starts may not be the one that opens it.
 */
export class PressedNotice {
  #place: NoticePlace | undefined;
  #until = 0;
  #presses = 0;
  #moves = 0;
  #opening = false;
  constructor(private now = Date.now) {}
  press(place: NoticePlace): void {
    this.#place = place;
    this.#until = this.now() + pressedFor;
    this.#presses++;
  }
  /**
   * The reader goes somewhere of their own accord. What it returns says whether
   * they went nowhere else and pressed no notification since, for a way there
   * that takes a while: ask before the last step, which may be a move itself.
   */
  moved(): () => boolean {
    this.#place = undefined;
    this.#moves++;
    const [presses, moves] = [this.#presses, this.#moves];
    return () => presses === this.#presses && moves === this.#moves;
  }
  clear(): void {
    this.moved();
  }
  /**
   * Opens what was pressed, if it can be yet. open must not reject; wanted says
   * whether it still is what the reader waits for.
   */
  async settle(
    client: { readonly settled: boolean },
    open: (place: NoticePlace, wanted: () => boolean) => Promise<void>,
  ): Promise<void> {
    if (this.#opening || !this.#place) return;
    this.#opening = true;
    try {
      while (this.#place && client.settled) {
        const place = this.#place;
        this.#place = undefined;
        const [until, presses, moves] = [this.#until, this.#presses, this.#moves];
        const wanted = () =>
          this.now() < until && presses === this.#presses && moves === this.#moves;
        if (wanted()) await open(place, wanted);
      }
    } finally {
      this.#opening = false;
    }
  }
}

/**
 * Asks for the permission once ever. The system may leave its answer at
 * "default", as for an app it will not let notify, so that it was asked is kept
 * here: judged by the answer alone, every message sent would ask again.
 */
export class NoticePermission {
  #asking: Promise<void> | undefined;
  constructor(
    private center: Pick<NoticeCenter, "requestPermission">,
    private kept: { read: () => Promise<string | null>; write: (value: string) => Promise<void> },
  ) {}
  async asked(): Promise<boolean> {
    return (await this.kept.read()) !== null;
  }
  ask(): Promise<void> {
    this.#asking ??= (async () => {
      if (await this.asked()) return;
      await this.center.requestPermission();
      await this.kept.write("asked");
    })().catch((cause) => {
      // It was not asked, or that is not known: the next message asks again.
      this.#asking = undefined;
      throw cause;
    });
    return this.#asking;
  }
}

/** What the settings say of notifications, nothing while there is nothing to do. */
export const noticeTrouble = (
  permission: Permission,
  asked: boolean,
): "off" | "unavailable" | undefined =>
  permission === "denied"
    ? "off"
    : permission === "unavailable" || (permission === "default" && asked)
      ? "unavailable"
      : undefined;
