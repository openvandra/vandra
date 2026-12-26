import type { Remote } from "@openvandra/keywire/state";
import { followLive, type Item, liveLog } from "@vandra/app";
import { useEffect, useState } from "react";

const none: Item[] = [];

// useLiveItems follows the items session's agent is writing, from the
// Node's live log: a streamed reply comes as what it adds, not whole again
// with each update.
export function useLiveItems(client: Remote, session: string): Item[] {
  const [items, setItems] = useState<Item[]>(none);
  useEffect(() => {
    setItems(none);
    return followLive(client, liveLog(session), setItems);
  }, [client, session]);
  return items;
}
