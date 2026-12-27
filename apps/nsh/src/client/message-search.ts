import { Failure } from "@openvandra/keywire/state";
import type { PastSession, Session } from "@vandra/app";
import { usageId } from "@vandra/app";
import { type Found, found, hitsFound } from "../shared/searchHits.ts";
import { replacements } from "./list-updates.ts";
import type { MachineAnswer } from "./machine-search.ts";

// FoundRow is one conversation a message search found on a machine.
export type FoundRow = Found & { node: string; machine: string };

export type FoundMessages = {
  rows: FoundRow[];
  // partial says some machine is still reading its history or did not answer.
  partial: boolean;
  // error is why every machine failed, if each did.
  error?: unknown;
};

type Held = {
  key: string;
  name: string;
  sessions: readonly Session[];
  history?: readonly PastSession[];
};

// foundMessages is what machines answered text with: each machine's finds,
// in what was said then in titles alone, in the order they answered for,
// which is here's first. A machine no longer known adds none.
export function foundMessages(
  text: string,
  answers: readonly MachineAnswer[],
  machines: readonly Held[],
  untitled: string,
): FoundMessages {
  const byKey = new Map(machines.map((m) => [m.key, m]));
  const heading = (s: Session) => ({ title: s.title || untitled });
  const rows = answers.flatMap(({ key, out }) => {
    const machine = byKey.get(key);
    if (!machine || !out) return [];
    return found(text, out.hits, [...machine.sessions], [...(machine.history ?? [])], heading).map(
      (f) => ({ ...f, node: key, machine: machine.name }),
    );
  });
  const failed = answers.filter((a) => a.error !== undefined);
  return {
    rows,
    partial: answers.some((a) => a.out?.partial || a.error !== undefined),
    ...(answers.length > 0 && failed.length === answers.length ? { error: failed[0]!.error } : {}),
  };
}

// foundMentions is what one machine answered within a page: only what was
// said, and only what can be opened.
export function foundMentions(
  answer: MachineAnswer,
  sessions: Session[],
  history: readonly PastSession[],
  untitled: string,
): Found[] {
  return answer.out
    ? hitsFound(answer.out.hits, sessions, [...history], (s) => s.title || untitled).filter(
        (f) => f.open,
      )
    : [];
}

// searchFailure is why a search failed, to show: words.unavailable for a
// Node that keeps no index, which a page leaves empty, or else the error.
export function searchFailure(
  error: unknown,
  words: { unavailable: string; failed: string },
): string {
  if (error instanceof Failure && error.code === "unavailable") return words.unavailable;
  return words.failed.replace("{error}", error instanceof Error ? error.message : String(error));
}

// A mounted search keeps an index for each machine. Remote hits take
// precedence over local title matches for the same native conversation.
export class MessageMatches {
  #sessions?: readonly Session[];
  #byKey = new Map<string, Session>();
  #titles = new Map<string, FoundRow>();
  #text = "";
  #name = "";
  #untitled = "";
  #history?: readonly PastSession[];
  #answer?: MachineAnswer;
  #hits = new Map<string, FoundRow>();
  #rows: FoundRow[] = [];
  #limit = 0;
  more = false;

  read(
    machine: Held,
    text: string,
    untitled: string,
    answer: MachineAnswer | undefined,
    limit: number,
  ) {
    const heading = (s: Session) => s.title || untitled;
    const keyOf = (s: Session) => (s.native ? usageId(s.agent, s.native) : s.id);
    const describe = (f: Found) => ({ ...f, node: machine.key, machine: machine.name });
    const query = text.trim().toLocaleLowerCase();
    const changed =
      this.#text !== query || this.#name !== machine.name || this.#untitled !== untitled;
    const edits =
      !changed && this.#sessions ? replacements(this.#sessions, machine.sessions) : undefined;
    const reset =
      !edits || edits.some((e) => e.before.id !== e.after.id || keyOf(e.before) !== keyOf(e.after));
    let hitsChanged = reset || answer !== this.#answer || this.#history !== machine.history;
    let dirty = reset || limit !== this.#limit;
    const update = (s: Session) => {
      const key = keyOf(s);
      this.#byKey.set(key, s);
      if (this.#hits.has(key)) hitsChanged = true;
      const title = heading(s);
      if (!query || !title.toLocaleLowerCase().includes(query)) {
        if (this.#titles.delete(key)) dirty = true;
        return;
      }
      this.#titles.set(
        key,
        describe({
          key,
          title,
          agent: s.agent,
          atMs: Number(s.createdMs),
          open: { session: s.id },
        }),
      );
      dirty = true;
    };
    if (reset) {
      this.#byKey.clear();
      this.#titles.clear();
      for (const s of machine.sessions) if (!this.#byKey.has(keyOf(s))) update(s);
    } else {
      for (const { before, after } of edits) {
        if (
          before.title === after.title &&
          before.agent === after.agent &&
          before.createdMs === after.createdMs
        )
          continue;
        if (this.#byKey.get(keyOf(after))?.id === after.id) update(after);
      }
    }
    if (hitsChanged) {
      const hits = answer?.out?.hits ?? [];
      const matching = hits.flatMap((h) => this.#byKey.get(usageId(h.agent, h.native)) ?? []);
      const next = new Map<string, FoundRow>();
      if (hits.length)
        for (const row of hitsFound(hits, matching, [...(machine.history ?? [])], heading)) {
          const prior = this.#hits.get(row.key);
          next.set(
            row.key,
            prior &&
              prior.hit === row.hit &&
              prior.title === row.title &&
              !changed &&
              JSON.stringify(prior.open) === JSON.stringify(row.open)
              ? prior
              : describe(row),
          );
        }
      this.#hits = next;
      dirty = true;
    }
    this.#sessions = machine.sessions;
    this.#history = machine.history;
    this.#answer = answer;
    this.#text = query;
    this.#name = machine.name;
    this.#untitled = untitled;
    this.#limit = limit;
    if (dirty) {
      const rows = [...this.#hits.values()];
      for (const [key, row] of this.#titles) {
        if (rows.length > limit) break;
        if (!this.#hits.has(key)) rows.push(row);
      }
      this.more = rows.length > limit;
      this.#rows = rows.slice(0, limit);
    }
    return this.#rows;
  }
}
