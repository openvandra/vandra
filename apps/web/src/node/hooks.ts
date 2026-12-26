import type { LogHandler, Remote, Row } from "@openvandra/keywire/state";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { heldLog, holdLog, type KeptLog, loadLog, saveLog } from "./logCache.ts";
import { heldMirror, keepMirror, loadMirror } from "./mirrorCache.ts";
import { type SharedMirror, streamsOf } from "./streams.ts";

// noRows stands for rows not yet told, where those count as none.
export const noRows: readonly Row[] = [];

// keepRowsAfterMs is how long a kept collection stays unchanged before it
// is kept again.
const keepRowsAfterMs = 2000;

// useCollection mirrors a collection while the component is mounted; it is
// undefined until the Node has told it once, so none is told from not yet.
// With keep, the key of its Node, it is kept: shown next time at once as
// it last was, from memory or storage, while the Node is asked again.
export function useCollection(
  client: Remote,
  collection: string,
  keep?: string,
): Row[] | undefined {
  const heldOf = () => {
    const h = keep ? heldMirror(keep, collection) : undefined;
    return h && sameBytes(h.node, client.key) ? h : undefined;
  };
  const [rows, setRows] = useState<Row[] | undefined>(() => heldOf()?.rows);
  // biome-ignore lint/correctness/useExhaustiveDependencies: heldOf reads only what the effect depends on.
  useEffect(() => {
    const held = heldOf();
    setRows(held?.rows);
    let timer: ReturnType<typeof setTimeout> | undefined;
    const save = () => {
      clearTimeout(timer);
      timer = undefined;
      const copy = mirror.copy();
      if (keep && copy) void keepMirror(keep, collection, copy);
    };
    const onChange = () => {
      if (!mirror.synced) return;
      setRows([...mirror.rows()]);
      if (keep && timer === undefined) timer = setTimeout(save, keepRowsAfterMs);
    };
    const mirror: SharedMirror = streamsOf(client).mirror(collection, onChange, held);
    let closed = false;
    // What storage keeps shows until the Node is heard from.
    if (keep && !held)
      void loadMirror(keep, collection).then((copy) => {
        if (!closed && copy && sameBytes(copy.node, client.key) && !mirror.synced)
          setRows(copy.rows);
      });
    return () => {
      closed = true;
      if (timer !== undefined) save();
      mirror.close();
    };
  }, [client, collection, keep]);
  return rows;
}

// useCollections mirrors a collection on each of clients, in their order;
// each is undefined until its Node has told it once.
export function useCollections(clients: Remote[], collection: string): (Row[] | undefined)[] {
  const [rows, setRows] = useState<(Row[] | undefined)[]>([]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: The clients themselves, not the array holding them.
  useEffect(() => {
    setRows(clients.map(() => undefined));
    const mirrors = clients.map((client, i) => {
      const mirror = streamsOf(client).mirror(collection, () => {
        if (!mirror.synced) return;
        setRows((all) => all.map((r, j) => (j === i ? [...mirror.rows()] : r)));
      });
      return mirror;
    });
    return () => {
      for (const mirror of mirrors) mirror.close();
    };
  }, [...clients, collection]);
  return rows;
}

// LogView is what a client has of a log: its entries from offset base on,
// under epoch.
export interface LogView {
  entries: Uint8Array[];
  base: bigint;
  epoch: Uint8Array;
}

// LogPages is a LogView that starts at the log's latest entries and can
// load earlier ones.
export interface LogPages extends LogView {
  // loadEarlier fetches the entries before base; loading says it is.
  loadEarlier: () => void;
  loading: boolean;
  // arrived is how much of the latest entries asked for has come, 0 to
  // 1, while it is held and the log is known to hold them all.
  arrived?: number;
  // behind says what is shown is as it was kept, the Node yet to say it
  // has sent what came since.
  behind: boolean;
}

const emptyLog: LogView = { entries: [], base: 0n, epoch: new Uint8Array(0) };

// maxBack bounds the entries read back past what was asked for, to reach
// where a group starts; a longer group is shown from within.
const maxBack = 2000;

// maxAsk bounds the entries asked for at once, as the Node does.
const maxAsk = 1024;

// fillAsk is how many entries reading back to a group's start asks for
// first.
const fillAsk = 32;

// needsFill says whether view, a log's latest entries, starts within a
// group that has yet to be read back to its start. That is done once per
// epoch: a group longer than maxBack is then shown from within, not read on
// back maxBack entries at a time.
export function needsFill(
  view: LogView,
  filled: Uint8Array | null,
  starts: ((entry: Uint8Array) => boolean) | undefined,
): boolean {
  const first = view.entries[0];
  return (
    starts !== undefined &&
    first !== undefined &&
    view.base > 0n &&
    filled !== view.epoch &&
    !starts(first)
  );
}

// A tail cut through an old group may already hold whole groups. Open
// there and keep the fragment for loadEarlier: completing it can fetch
// megabytes unrelated to the latest messages. Keep at least the previous
// group with the latest, so a new prompt still shows what it follows.
function openingCut(view: LogView, starts?: (entry: Uint8Array) => boolean): number {
  if (!starts || view.base === 0n) return 0;
  const cut = view.entries.findIndex(starts);
  if (cut <= 0) return 0;
  for (let i = cut + 1; i < view.entries.length; i++) {
    if (starts(view.entries[i]!)) return cut;
  }
  return 0;
}

// groupCut is where, in entries whose first read were read back, a view
// may start: at the latest group start that keeps at least want of them,
// at their first without groups, or -1 if none of them starts one.
export function groupCut(
  entries: Uint8Array[],
  read: number,
  want: number,
  starts: ((entry: Uint8Array) => boolean) | undefined,
): number {
  if (read < want) return -1;
  if (!starts) return 0;
  for (let i = read - want; i >= 0; i--) {
    if (starts(entries[i] as Uint8Array)) return i;
  }
  return -1;
}

// arrivedOf is how much of a tail of tail entries held has, if the log
// holds more than the tail, which a tail starting past the log's start
// says; otherwise how many are coming is unknown.
export function arrivedOf(held: LogView, tail: number): number | undefined {
  if (held.base === 0n || tail === 0) return undefined;
  return Math.min(1, held.entries.length / tail);
}

// holdMs bounds how long a catching-up log is held: a Node released
// before batches said synced never says so, and a slow one is shown late.
export const holdMs = 1000;

// caughtUp follows a log for show, which is given each change to what is
// shown. What comes while the subscription catches up (from from, the
// entries already shown, or from a reset) is held and shown at once when
// it reaches the log's end: a tail longer than a page comes in several
// batches, and one cut through a turn shows a state it never had. Held
// longer than holdMs, it shows as it is. Once caught up, each batch shows
// as it comes. The Node sends no more while catching up than a tail, or
// it starts over at one. close stops its timer. holding, if given, hears
// what is held as it grows.
export function caughtUp(
  show: (next: (view: LogView) => LogView) => void,
  from?: LogView,
  holding?: (held: LogView) => void,
): LogHandler & { close(): void } {
  let held: LogView | undefined = from ?? emptyLog;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const stop = () => {
    clearTimeout(timer);
    timer = undefined;
  };
  const release = () => {
    stop();
    const whole = held;
    held = undefined;
    if (!whole) return;
    // A reader of a cached tail may already have loaded an earlier page
    // while waiting for the Node. Append only what came since that tail.
    show((v) =>
      from && whole.epoch === from.epoch && v.epoch === from.epoch && v.base < from.base
        ? { ...v, entries: [...v.entries, ...whole.entries.slice(from.entries.length)] }
        : whole,
    );
  };
  const wait = () => {
    stop();
    timer = setTimeout(release, holdMs);
  };
  // With nothing to show, the wait starts now.
  if (!from) wait();
  return {
    reset: (base, epoch) => {
      held = { entries: [], base, epoch };
      holding?.(held);
      wait();
    },
    entries: (_, batch, synced) => {
      if (!held) {
        show((v) => ({ ...v, entries: [...v.entries, ...batch] }));
        return;
      }
      if (batch.length) held = { ...held, entries: [...held.entries, ...batch] };
      holding?.(held);
      if (synced) release();
      else if (timer === undefined) wait();
    },
    close: stop,
  };
}

// keepAfterMs is how long a log's view stays unchanged before it is kept.
const keepAfterMs = 2000;

// useLog follows a log while the component is mounted, from its last tail
// entries; loadEarlier pages back step entries at a time. With starts,
// which says whether an entry begins a group (such as a turn), it opens
// at a group start. When deferPartial permits, skip a fragment of an
// earlier group when the tail already contains enough newer groups.
// With keep, its latest entries are kept under that name: shown from there
// at once next time, and followed on from them. With opening, a log held
// nowhere is followed from where it says, if it can: so many bytes of its
// latest entries rather than tail of them, which can be megabytes; where
// it says nothing, from the last tail entries. With earlier, loadEarlier
// reads back as many entries as it says, step where it says nothing.
export function useLog(
  client: Remote,
  log: string,
  {
    tail = 400,
    step = 200,
    deferPartial,
    starts,
    keep,
    opening,
    earlier,
  }: {
    tail?: number;
    step?: number;
    deferPartial?: (epoch: Uint8Array) => boolean;
    starts?: (entry: Uint8Array) => boolean;
    keep?: string;
    opening?: () => Promise<{ epoch: Uint8Array; offset: bigint } | undefined>;
    earlier?: (epoch: Uint8Array, before: bigint) => Promise<number | undefined>;
  } = {},
): LogPages {
  // What this page last showed of the log shows at once, before storage
  // or the Node is heard from.
  const heldOf = () => {
    const h = keep ? heldLog(keep) : undefined;
    return h && keptFor(h, log, client.key) ? h : undefined;
  };
  const [view, setView] = useState<LogView>(() => heldOf() ?? emptyLog);
  const [loading, setLoading] = useState(false);
  const [arrived, setArrived] = useState<number>();
  const [behind, setBehind] = useState(true);
  const current = useRef(view);
  current.current = view;
  const [filled, setFilled] = useState<Uint8Array | null>(null);
  const canDefer = deferPartial?.(view.epoch);
  // biome-ignore lint/correctness/useExhaustiveDependencies: Appends leave the opening in place. Scan only when a different tail arrives.
  const cut = useMemo(
    () => (!canDefer || filled === view.epoch ? 0 : openingCut(view, starts)),
    [view.epoch, view.base, view.entries[0], filled, starts, canDefer],
  );
  const shown = useMemo(
    () =>
      cut ? { ...view, base: view.base + BigInt(cut), entries: view.entries.slice(cut) } : view,
    [view, cut],
  );
  const generation = useRef(0);
  const openingRef = useRef(opening);
  openingRef.current = opening;
  const earlierRef = useRef(earlier);
  earlierRef.current = earlier;
  // biome-ignore lint/correctness/useExhaustiveDependencies: heldOf reads only what the effect depends on.
  useEffect(() => {
    let sub: { close(): void } | undefined;
    let closed = false;
    let stopHold = () => {};
    const follow = (from?: LogView) => {
      if (closed) return;
      setView(from ?? emptyLog);
      const handler = caughtUp(setView, from, (held) => setArrived(arrivedOf(held, tail)));
      stopHold = handler.close;
      const heard: LogHandler = {
        reset: (offset, epoch) => handler.reset?.(offset, epoch),
        entries: (offset, batch, synced) => {
          handler.entries(offset, batch, synced);
          if (synced) setBehind(false);
        },
      };
      sub = streamsOf(client).log(log, heard, {
        tail,
        ...(from && {
          from: { epoch: from.epoch, offset: from.base + BigInt(from.entries.length) },
        }),
      });
    };
    // fresh follows a log held nowhere, from where opening says.
    const fresh = () => {
      if (closed) return;
      const open = openingRef.current;
      if (!open) return follow();
      open().then(
        (at) => follow(at && { epoch: at.epoch, base: at.offset, entries: [] }),
        () => follow(),
      );
    };
    setArrived(undefined);
    setLoading(false);
    setBehind(true);
    const held = heldOf();
    if (held) follow(held);
    else if (keep) {
      setView(emptyLog);
      void loadLog(keep).then((saved) =>
        saved && keptFor(saved, log, client.key) ? follow(saved) : fresh(),
      );
    } else fresh();
    return () => {
      closed = true;
      generation.current++;
      stopHold();
      sub?.close();
    };
  }, [client, log, tail, keep]);

  // What is shown is held at once and kept in storage once it settles, or
  // as the log is left.
  const unkept = useRef<(() => void) | undefined>(undefined);
  useEffect(() => {
    if (!keep || view.epoch.length === 0) return;
    const node = client.key;
    if (!node) return;
    const copy: KeptLog = { ...view, node, collection: log };
    holdLog(keep, copy);
    const save = () => {
      unkept.current = undefined;
      void saveLog(keep, copy);
    };
    unkept.current = save;
    const timer = setTimeout(save, keepAfterMs);
    return () => clearTimeout(timer);
  }, [keep, view, client, log]);
  useEffect(() => () => unkept.current?.(), []);

  // Read a page, or just fill the leading fragment, back to a group
  // start. Never continue a series of reads after the reader has left.
  const readBack = useCallback(
    async (fill: boolean) => {
      const from = current.current;
      const started = generation.current;
      const stale = () => started !== generation.current || current.current.epoch !== from.epoch;
      let { base, entries } = from;
      const want = fill ? 0 : ((await earlierRef.current?.(from.epoch, base)) ?? step);
      if (stale()) return;
      let read = 0;
      // Reading back to where a group starts asks for few at first: the
      // start is often near, and entries can be large.
      let ask = want === 0 ? Math.min(step, fillAsk) : Math.min(want, maxAsk);
      let cut = groupCut(entries, read, want, starts);
      while (base > 0n && (read < want || (cut < 0 && read < want + maxBack))) {
        const earlier = await client.readLog(log, from.epoch, base, ask);
        if (stale()) return;
        ask = Math.min(ask * 2, maxAsk);
        if (!sameBytes(earlier.epoch, from.epoch)) return;
        if (earlier.entries.length === 0) break;
        base = earlier.offset;
        entries = [...earlier.entries, ...entries];
        read += earlier.entries.length;
        cut = groupCut(entries, read, want, starts);
      }
      // Reveal a deferred fragment only with the page that fills it.
      if (fill) setFilled(from.epoch);
      // What was read before the group start is left for a later read.
      if (cut > 0) {
        base += BigInt(cut);
        entries = entries.slice(cut);
      }
      // Kept only if the view is still where it was read from: after a
      // reset the subscription has started over.
      setView((v) =>
        v.epoch === from.epoch && v.base === from.base
          ? {
              ...v,
              base,
              entries: [...entries.slice(0, entries.length - from.entries.length), ...v.entries],
            }
          : v,
      );
    },
    [client, log, step, starts],
  );

  const loadEarlier = useCallback(() => {
    if (current.current.base === 0n || loading) return;
    const started = generation.current;
    const fill = needsFill(current.current, filled, starts);
    // An automatic fill is attempted once, even if the read fails.
    if (fill && !cut) setFilled(current.current.epoch);
    setLoading(true);
    readBack(fill)
      .catch(() => {})
      .finally(() => {
        if (generation.current === started) setLoading(false);
      });
  }, [readBack, loading, filled, starts, cut]);

  useEffect(() => {
    if (!cut && needsFill(view, filled, starts)) loadEarlier();
  }, [view, cut, starts, filled, loadEarlier]);

  return { ...shown, loadEarlier, loading, behind, ...(arrived !== undefined && { arrived }) };
}

// keptFor says kept is a copy of log on the Node whose key is node.
const keptFor = (kept: KeptLog, log: string, node: Uint8Array | undefined) =>
  kept.collection === log && sameBytes(kept.node, node);

function sameBytes(a: Uint8Array, b: Uint8Array | undefined): boolean {
  return b !== undefined && a.length === b.length && a.every((v, i) => v === b[i]);
}
