import type { LogSubscription, Remote } from "@openvandra/keywire/state";
import { type Item, LiveItems, liveLog, Resubscribes } from "@vandra/app";

import { captureText, type LiveText } from "./live-text.ts";
import { measured } from "./profile.ts";
import { accessLost } from "./settings-mirrors.ts";

const maxBytes = 8 * 1024 * 1024;
const maxItems = 500;

// Follow the live log as the web client does, telling also whether it is
// caught up, and with an explicit bound on what one read of it holds: past
// that it is read again from its start a while later, with no items
// meanwhile, as after any other failure. The transcript still brings each
// item once written.
export function followLive(
  remote: Pick<Remote, "log">,
  session: string,
  changed: (items: Item[]) => void,
  failed: (error: unknown) => void,
  syncing: (pending: boolean) => void = () => {},
) {
  const dirty = new Set<LiveText>();
  const live = new LiveItems((item) => captureText(item, dirty));
  const again = new Resubscribes();
  let log: LogSubscription | undefined;
  let retry: ReturnType<typeof setTimeout> | undefined;
  let reading = 0;
  let bytes = 0;
  const followAgain = () => {
    dirty.clear();
    reading++;
    log?.close();
    log = undefined;
    live.reset();
    changed([]);
    // Nothing live is to come until then, so nothing waits for it.
    syncing(false);
    clearTimeout(retry);
    retry = setTimeout(follow, again.failed());
  };
  const follow = () => {
    const mine = ++reading;
    live.reset();
    bytes = 0;
    syncing(true);
    log = remote.log(liveLog(session), {
      reset: () => {
        if (mine !== reading) return;
        live.reset();
        bytes = 0;
        syncing(true);
        changed([]);
      },
      entries: (_offset, entries, synced) => {
        if (mine !== reading) return;
        const before = live.revision;
        bytes += entries.reduce((sum, entry) => sum + entry.byteLength, 0);
        try {
          if (
            bytes > maxBytes ||
            !measured("liveDecodeApply", () => live.apply(entries)) ||
            live.size > maxItems
          ) {
            followAgain();
            return;
          }
        } catch (error) {
          failed(error);
          followAgain();
          return;
        }
        if (live.revision !== before) changed(live.items());
        for (const buffer of dirty) buffer.notify();
        dirty.clear();
        syncing(!synced);
      },
    });
  };
  const stop = () => {
    dirty.clear();
    reading++;
    clearInterval(check);
    clearTimeout(retry);
    log?.close();
    log = undefined;
  };
  // A refusal is told to the subscription, which says nothing of it.
  // Let the conversation check it before parking a session or reconnecting.
  const accessError = () => (accessLost(log?.error) ? log?.error : undefined);
  const check = setInterval(() => {
    const error = accessError();
    if (error) {
      stop();
      live.reset();
      failed(error);
      changed([]);
      syncing(false);
    } else if (log?.error) followAgain();
  }, 1000);
  follow();
  return Object.assign(stop, { accessError });
}
