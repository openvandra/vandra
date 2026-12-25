import type { Remote } from "@openvandra/keywire/state";
import { API, query, type TranscriptMatch } from "@vandra/app";

// Coalesce updates during a scan into a single follow-up. Resetting the
// timer on every live chunk would starve find until the turn ended.
export function followMatches(
  client: Pick<Remote, "query">,
  target: { session: string; text: string; index: bigint; item: string },
  show: (match?: TranscriptMatch) => void,
) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let request = { ...target, occurrence: 0 };
  let scanning = false;
  let changed = false;
  const controller = new AbortController();
  let closed = false;
  async function scan() {
    timer = undefined;
    scanning = true;
    changed = false;
    const match = await query(client, API.transcriptFind, request, controller.signal).catch(
      () => undefined,
    );
    scanning = false;
    if (closed) return;
    // A growing reply before this one can change the global index.
    if (match?.item) {
      request = { ...target, item: match.item, occurrence: match.occurrence, index: 0n };
    }
    show(match);
    if (changed) refresh();
  }
  function refresh() {
    changed = true;
    if (!closed && !scanning && timer === undefined) timer = setTimeout(scan, 500);
  }
  timer = setTimeout(scan, 200);
  return {
    refresh,
    close() {
      closed = true;
      controller.abort();
      clearTimeout(timer);
    },
  };
}
