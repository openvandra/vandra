import type { PastSession } from "@vandra/app";
import { cleanup, computed, effect, signal } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import type { MachineAnswer } from "./client/machine-search.ts";
import { type FoundRow, MessageMatches, searchFailure } from "./client/message-search.ts";
import { searchMachines } from "./client/search-choices.ts";
import { TimeoutError } from "./client/timeout.ts";
import { sharedText, t } from "./views/messages.ts";
import { SearchPage, type SearchResult } from "./views/SearchPage.tsx";

// wait is how long typing pauses before the machines are asked.
const wait = 250;

// MessageSearch searches what was said on every machine that is connected,
// here's first, and opens what it finds there.
export function MessageSearch(props: {
  client: NativeClient;
  state: Snapshot;
  text: string;
  onText: (text: string) => void;
  onOpen: (node: string, target: { session: string } | { past: PastSession }) => void;
}) {
  const history = signal(props.client.machineSearch.history);
  cleanup(props.client.machineSearch.watch(history.set));
  cleanup(props.client.machineSearch.hold());
  const machines = computed(() => searchMachines(props.state, history()));
  // Asked again only as machines come and go, not as what they hold changes.
  const keys = computed(() =>
    machines()
      .filter((m) => m.connected)
      .map((m) => m.key)
      .join(","),
  );
  const answers = signal(new Map<string, MachineAnswer>());
  const limit = signal(40);
  const requests = new Map<string, AbortController>();
  let query = "";
  const received = new Map<string, MachineAnswer>();
  const clear = () => {
    for (const ac of requests.values()) ac.abort();
    requests.clear();
    received.clear();
  };
  effect(() => {
    const text = props.text.trim();
    const online = new Set<string>(keys().split(",").filter(Boolean));
    if (query !== text) {
      clear();
      query = text;
      limit.set(40);
    }
    for (const [key, ac] of requests)
      if (!online.has(key)) {
        ac.abort();
        requests.delete(key);
        received.delete(key);
      }
    answers.set(new Map(received));
    if (!text) return;
    for (const key of online) {
      if (requests.has(key)) continue;
      const ac = new AbortController();
      requests.set(key, ac);
      const timer = setTimeout(() => {
        void props.client.machineSearch.ask(
          [key],
          text,
          "",
          (answer) => {
            if (ac.signal.aborted || query !== text) return;
            received.set(key, answer);
            answers.set(new Map(received));
          },
          ac.signal,
        );
      }, wait);
      ac.signal.addEventListener("abort", () => clearTimeout(timer), { once: true });
    }
  });
  cleanup(clear);
  const indexes = new Map<string, MessageMatches>();
  const results = new WeakMap<FoundRow, SearchResult>();
  const shown = computed(() => {
    const text = props.text.trim();
    const current = answers();
    const peers = machines();
    const status: string[] = [];
    const rows: SearchResult[] = [];
    let more = false;
    for (const key of indexes.keys()) if (!peers.some((m) => m.key === key)) indexes.delete(key);
    if (text)
      for (const peer of peers) {
        const answer = peer.connected && query === text ? current.get(peer.key) : undefined;
        const state = !peer.connected
          ? "Offline"
          : !answer
            ? "Searching…"
            : answer.error instanceof TimeoutError
              ? "Timed out"
              : answer.error !== undefined
                ? searchFailure(answer.error, {
                    unavailable: sharedText("search.unavailable"),
                    failed: sharedText("search.failed"),
                  })
                : answer.out?.partial
                  ? sharedText("search.partial")
                  : "";
        if (state) status.push(`${peer.name} · ${state}`);
        const index = indexes.get(peer.key) ?? new MessageMatches();
        indexes.set(peer.key, index);
        for (const f of index.read(peer, text, t("session.untitled"), answer, limit())) {
          const machine = peers.length > 1 ? f.machine : undefined;
          const prior = results.get(f);
          if (prior && prior.machine === machine) {
            rows.push(prior);
            continue;
          }
          const row = {
            id: f.key,
            node: f.node,
            machine,
            agent: f.agent,
            title: f.title,
            excerpt: f.hit ? f.hit.before + f.hit.match + f.hit.after : undefined,
            matches: f.hit?.matches,
            target: f.open ?? undefined,
            atMs: f.atMs,
          };
          results.set(f, row);
          rows.push(row);
        }
        more ||= index.more;
      }
    return { rows, status, more };
  });
  return (
    <SearchPage
      query={props.text}
      resultQuery={props.text.trim()}
      rows={shown().rows}
      status={shown().status}
      onMore={shown().more ? () => limit.set(limit() + 40) : undefined}
      onQuery={props.onText}
      onOpen={(row) => {
        if (!row.target) return;
        if ("session" in row.target) return props.onOpen(row.node, row.target);
        const id = row.target.past;
        const past = history()
          .get(row.node)
          ?.find((p) => p.id === id);
        if (past) props.onOpen(row.node, { past });
      }}
    />
  );
}
