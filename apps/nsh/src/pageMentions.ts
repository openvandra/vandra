import type { PastSession, Session } from "@vandra/app";
import { cleanup, signal } from "nsh";
import type { NativeClient } from "./client/client.ts";
import type { MachineAnswer } from "./client/machine-search.ts";
import { foundMentions, searchFailure } from "./client/message-search.ts";
import { type Answer, latestSearch } from "./shared/latestSearch.ts";
import { sharedText, t } from "./views/messages.ts";
import type { PageMention } from "./views/PageMentions.tsx";

// pageMentions is what was said, on the machine in view and within project
// if given, that mentions a page's search text, once the Node answers the
// text as it now is. A Node that keeps no index shows no failure here.
export function pageMentions(client: NativeClient, project = "") {
  const answer = signal<Answer<MachineAnswer[]> | undefined>(undefined);
  let request = new AbortController();
  const searcher = latestSearch(
    (text) =>
      client.machineSearch.ask([client.snapshot.nodeId], text, project, undefined, request.signal),
    answer.set,
  );
  cleanup(() => {
    request.abort();
    searcher.stop();
  });
  return {
    search: (text: string) => {
      request.abort();
      answer.set(undefined);
      request = new AbortController();
      searcher.search(text);
    },
    // found is the answer to text, for sessions and history as held now.
    found(text: string, sessions: readonly Session[], history: readonly PastSession[]) {
      const a = answer();
      const one = a?.out?.[0];
      if (!a || !one || a.text !== text.trim() || one.key !== client.snapshot.nodeId)
        return undefined;
      const failed =
        one.error === undefined
          ? ""
          : searchFailure(one.error, {
              unavailable: "",
              failed: sharedText("search.failed"),
            });
      const rows: PageMention[] = foundMentions(
        one,
        [...sessions],
        history,
        t("session.untitled"),
      ).map((f) => ({
        id: f.key,
        title: f.title,
        agent: f.agent,
        excerpt: f.hit ? f.hit.before + f.hit.match + f.hit.after : "",
        atMs: f.atMs,
        target: f.open!,
      }));
      return { query: a.text, rows, ...(failed ? { error: failed } : {}) };
    },
  };
}
