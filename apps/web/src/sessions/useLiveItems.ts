import type { LogSubscription, Remote } from "@bowl42/keywire/state";
import {
  decodeItem,
  type Item,
  LiveItems,
  liveCollection,
  liveLog,
  Resets,
  Resubscribes,
  rowsInstead,
  servesLiveLog,
} from "@vandra/app";
import { useEffect, useState } from "react";

const none: Item[] = [];

// askAgainMs spaces asking a Node that did not answer whether it keeps
// live logs.
const askAgainMs = 5000;

// refusedMs spaces looking whether the Node refused the log: a refusal
// is told to the subscription, which says nothing of it.
const refusedMs = 1000;

// useLiveItems follows the items session's agent is writing, from the
// Node's live log: a streamed reply comes as what it adds, not whole again
// with each update. The log is read from its start, and again from there,
// later each time, if what comes does not follow on from what is held.
// From a Node that keeps no live log, refuses this one, or whose log
// keeps not following on or starting over before it is caught up, the
// items come whole from its rows.
export function useLiveItems(client: Remote, session: string): Item[] {
  const [items, setItems] = useState<Item[]>(none);
  // rowsOf is the client and session whose items come from rows.
  const [rowsOf, setRowsOf] = useState<{ client: Remote; session: string }>();
  const rows = rowsOf?.client === client && rowsOf.session === session;

  useEffect(() => {
    if (!rows) return;
    const mirror = client.mirror(liveCollection(session), () => {
      if (mirror.synced) setItems(Array.from(mirror.rows(), (r) => decodeItem(r.data)));
    });
    return () => mirror.close();
  }, [client, session, rows]);

  useEffect(() => {
    if (rows) return;
    setItems(none);
    const live = new LiveItems();
    const again = new Resubscribes();
    const resets = new Resets();
    let sub: LogSubscription | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let asking: ReturnType<typeof setTimeout> | undefined;
    let closed = false;
    // followAgain follows the log anew in a while, or the rows after too many.
    const followAgain = () => {
      sub?.close();
      sub = undefined;
      const wait = again.failed();
      if (wait === undefined) setRowsOf({ client, session });
      else timer = setTimeout(follow, wait);
    };
    const follow = () => {
      live.reset();
      sub = client.log(liveLog(session), {
        reset: () => {
          live.reset();
          if (!resets.reset()) setRowsOf({ client, session });
        },
        entries: (_offset, entries, synced) => {
          if (live.apply(entries)) {
            if (synced) resets.synced();
            setItems(live.items());
            return;
          }
          followAgain();
        },
      });
    };
    const ask = () =>
      void servesLiveLog(client, session).then((served) => {
        if (closed) return;
        if (served === false) setRowsOf({ client, session });
        else if (served === undefined) asking = setTimeout(ask, askAgainMs);
      });
    const looking = setInterval(() => {
      const e = sub?.error;
      if (!e) return;
      if (rowsInstead(e)) setRowsOf({ client, session });
      else followAgain();
    }, refusedMs);
    follow();
    ask();
    return () => {
      closed = true;
      clearInterval(looking);
      clearTimeout(timer);
      clearTimeout(asking);
      sub?.close();
    };
  }, [client, session, rows]);
  return items;
}
