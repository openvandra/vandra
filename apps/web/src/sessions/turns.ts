import {
  decodeItem,
  decodeTurn,
  type Guest,
  type Session,
  SessionState,
  type Turn,
  type TurnNote,
  TurnStatus,
  type TurnVia,
  turnId,
} from "@vandra/app";
import { mcpToolName } from "@/components/tool-call-data";
import { formatNumber, numberFormat } from "../shared/format.ts";
import { getMessageLocale, t } from "../shared/messages.ts";
import { type Entry, runningTurnStart } from "./model.ts";
import { noteOf, sessionNote } from "./turnNote.ts";
import { countReason, noUnpriced, type Unpriced, unpricedOf } from "./unpriced.ts";

// unmarkedSteers are the agents whose steers look like prompts.
const unmarkedSteers = new Set(["codex", "pi"]);

type TurnState = "running" | "done" | "error" | "stopped";

// Row is a piece of the conversation as it is shown: a user's message, an
// agent's turn (what it did and said until the next user message), or a
// compaction, which divides turns.
export type Row =
  // turn is the id of the turn record the user's message started, if found.
  | { kind: "user"; entry: Entry & { kind: "message" }; turn?: string }
  | {
      kind: "turn";
      id: string;
      recordId?: string;
      state: TurnState;
      // byYou: a stopped turn was stopped by its user, not by the Node
      // going away.
      byYou?: boolean;
      guest?: Guest;
      durationMs?: number;
      // startedMs is when the turn began: its record's start, or its
      // user's message; endedMs, when its record says it ended.
      startedMs?: number;
      endedMs?: number;
      // usage is what the turn's requests to the model used, if any say.
      usage?: TurnUsage;
      // via is where a bridged turn's model requests left from.
      via?: TurnVia;
      // error is why the turn failed, as its record says, "" if it does
      // not say; unset for the session's latest, which says it below the
      // conversation.
      error?: string;
      failure?: Turn["outcome"];
      // note is what the Node says happened after the turn, unless the
      // session says it below the conversation.
      note?: TurnNote;
      entries: Entry[];
    }
  | { kind: "compaction"; entry: Entry & { kind: "compaction" } };

// TurnUsage is what a turn's requests used: the prompt read uncached,
// read from the cache and written to it, the output, the models asked in
// the order first asked, and what the priced requests cost in dollars,
// estimated the part at a reference's public prices; the others by why.
export type TurnUsage = {
  requests: number;
  input: number;
  cacheRead: number;
  cacheWrite: number;
  output: number;
  models: string[];
  cost: number;
  estimated: number;
  unpriced: number;
  why: Unpriced;
  // snapshot says it is the Node's sum as the turn ended, priced as the
  // providers were then; else it is summed from the requests, priced as
  // they are configured now.
  snapshot: boolean;
};

// addUsage counts a request's usage into what came before it.
function addUsage(before: TurnUsage | undefined, e: Entry & { kind: "usage" }): TurnUsage {
  const sum = before ?? {
    requests: 0,
    input: 0,
    cacheRead: 0,
    cacheWrite: 0,
    output: 0,
    models: [],
    cost: 0,
    estimated: 0,
    unpriced: 0,
    why: noUnpriced,
    snapshot: false,
  };
  return {
    requests: sum.requests + 1,
    input: sum.input + e.input,
    cacheRead: sum.cacheRead + e.cacheRead,
    cacheWrite: sum.cacheWrite + e.cacheWrite,
    output: sum.output + e.output,
    models: e.model && !sum.models.includes(e.model) ? [...sum.models, e.model] : sum.models,
    cost: sum.cost + (e.cost ?? 0),
    estimated: sum.estimated + (e.estimated ? (e.cost ?? 0) : 0),
    unpriced: sum.unpriced + (e.cost === undefined ? 1 : 0),
    why: e.cost === undefined ? countReason(sum.why, e.unpriced) : sum.why,
    snapshot: false,
  };
}

// recordedUsage is a turn's usage as its record has it.
const recordedUsage = (u: NonNullable<Turn["usage"]>): TurnUsage | undefined =>
  u.requests === 0n
    ? undefined
    : {
        requests: Number(u.requests),
        input: Number(u.input),
        cacheRead: Number(u.cacheRead),
        cacheWrite: Number(u.cacheWrite),
        output: Number(u.output),
        models: u.models,
        cost: u.cost,
        estimated: u.estimated,
        unpriced: Number(u.unpriced),
        why: unpricedOf(u.unpriced, u.why),
        snapshot: true,
      };

const ended = (status: TurnStatus | undefined): TurnState | undefined => {
  switch (status) {
    case TurnStatus.COMPLETED:
      return "done";
    case TurnStatus.FAILED:
      return "error";
    case TurnStatus.CANCELLED:
    case TurnStatus.INTERRUPTED:
      return "stopped";
  }
  return undefined;
};

const sameBytes = (a: Uint8Array, b: Uint8Array) =>
  a.length === b.length && a.every((x, i) => x === b[i]);

// rows groups entries into turns. Each turn is found by where it started
// in the transcript, from the Node's record of it, which gives how it
// ended, how long it took and what it used: one the Node ran, or one it
// found run elsewhere; the latest turn is the session's own while it runs.
// A turn that began before the view is found by the record whose range
// holds its first entry. A turn the agent began on its own has no
// message: it begins at its record's start. Where the Node has no record
// yet, a turn takes from its user's message, or the compaction before it,
// to its last entry, as the agent recorded them.
export function rows(
  entries: Entry[],
  s: Session,
  records: Turn[],
  base: bigint,
  epoch: Uint8Array,
): Row[] {
  const starts = new Map<number, Turn>();
  const woken: Turn[] = [];
  const here = records.filter((r) => sameBytes(r.epoch, epoch));
  // A prompt the agent did not record is its record's: several that failed
  // before the agent wrote anything start at the same place.
  const byId = new Map(here.map((r) => [r.id, r]));
  // failure is why record's turn failed, unless the session says it.
  const failure = (record: Turn | undefined) =>
    record?.outcome?.status === TurnStatus.FAILED &&
    !record.outcome.continued &&
    !(record.id === turnId(s.turns) && s.state === SessionState.IDLE)
      ? record.outcome.error
      : undefined;
  const note = (record: Turn | undefined) =>
    record?.id === turnId(s.turns) && sessionNote(s) ? undefined : noteOf(record?.outcome);
  for (const r of here) {
    if (r.start < base) continue;
    const at = Number(r.start - base);
    if (r.woken) woken.push(r);
    // The Node's own turn wins over one it found at the same place.
    else if (!r.external || !starts.has(at)) starts.set(at, r);
  }
  // holding is the record whose range holds the entry at at: of those
  // starting at or before it, the latest.
  const holding = (at: number | undefined) => {
    if (at === undefined) return undefined;
    const o = BigInt(at) + base;
    let found: Turn | undefined;
    for (const r of here)
      if (r.start <= o && (r.end === undefined || o < r.end) && (!found || r.start > found.start))
        found = r;
    return found;
  };
  // opened says a user's message or a compaction has begun a turn.
  let opened = false;
  woken.sort((a, b) => (a.start < b.start ? -1 : a.start > b.start ? 1 : 0));
  let nextWoken = 0;
  // wokenAt is the record of a turn the agent began on its own at e, if any.
  const wokenAt = (e: Entry): Turn | undefined => {
    let found: Turn | undefined;
    while (
      e.at !== undefined &&
      nextWoken < woken.length &&
      woken[nextWoken]!.start <= BigInt(e.at) + base
    )
      found = woken[nextWoken++];
    return found;
  };
  const out: Row[] = [];
  let turn: (Row & { kind: "turn" }) | undefined;
  let record: Turn | undefined;
  let asked: number | undefined;
  let interrupted = false;
  // turnAt is where the turn began in the view: at its first entry.
  let turnAt: number | undefined;
  // used holds what requests used before their turn's first entry.
  let used: TurnUsage | undefined;
  const close = () => {
    if (!turn) {
      // A turn that failed before its agent showed anything still says why.
      const error = failure(record);
      if (opened && record && error !== undefined)
        out.push({
          kind: "turn",
          id: `failed:${record.id}`,
          state: "error",
          error,
          failure: record.outcome,
          ...(record.via ? { via: record.via } : {}),
          entries: [],
        });
      const said = note(record);
      if (opened && record && said)
        out.push({
          kind: "turn",
          id: `noted:${record.id}`,
          state: ended(record.outcome?.status) ?? "done",
          note: said,
          entries: [],
        });
      return;
    }
    turn.state = interrupted ? "stopped" : (ended(record?.outcome?.status) ?? "done");
    const error = interrupted ? undefined : failure(record);
    if (error !== undefined) {
      turn.error = error;
      turn.failure = record?.outcome;
    }
    const said = note(record);
    if (said) turn.note = said;
    if (turn.state === "stopped" && record?.outcome?.status !== TurnStatus.INTERRUPTED)
      turn.byYou = true;
    const last = Math.max(...turn.entries.map((e) => e.timeMs ?? -Infinity));
    if (record?.endedMs && record.startedMs)
      turn.durationMs = Number(record.endedMs - record.startedMs);
    else if (asked !== undefined && last >= asked) turn.durationMs = last - asked;
    if (record?.startedMs) turn.startedMs = Number(record.startedMs);
    if (record?.endedMs) turn.endedMs = Number(record.endedMs);
    else if (asked !== undefined) turn.startedMs = asked;
    // What the Node summed as the turn ended counts all of it, whatever
    // the view holds.
    if (record?.usage) {
      const used = recordedUsage(record.usage);
      if (used) turn.usage = used;
      else delete turn.usage;
    }
    if (record?.via) turn.via = record.via;
    out.push(turn);
    turn = undefined;
    turnAt = undefined;
    interrupted = false;
  };
  // begin starts a turn at e, unless one has started.
  const begin = (e: Entry) => {
    if (!turn && !opened && !record) record = holding(e.at);
    turn ??= {
      kind: "turn",
      id: e.id,
      ...(record ? { recordId: record.id } : {}),
      state: "done",
      ...(record?.guest ? { guest: record.guest } : {}),
      entries: [],
      ...(used ? { usage: used } : {}),
    };
    turnAt ??= e.at;
    used = undefined;
    return turn;
  };
  for (const e of entries) {
    const began = wokenAt(e);
    if (began && !(e.kind === "message" && e.role === "user") && e.kind !== "compaction") {
      close();
      record = began;
      asked = Number(began.startedMs) || e.timeMs;
    }
    if (e.kind === "message" && e.role === "user") {
      // A steer the agent marked goes into the turn it was given to. Codex
      // and pi record a steer as another user item in the same range,
      // unmarked.
      if (record && e.steer) {
        begin(e).entries.push(e);
        continue;
      }
      if (
        unmarkedSteers.has(s.agent) &&
        record &&
        e.at !== undefined &&
        BigInt(e.at) + base > record.start &&
        (record.end !== undefined
          ? BigInt(e.at) + base < record.end
          : !record.outcome && record.id === turnId(s.turns) && s.state !== SessionState.IDLE)
      ) {
        begin(e).entries.push({ ...e, steer: true });
        continue;
      }
      close();
      opened = true;
      record = e.id.startsWith("prompt:")
        ? byId.get(e.id.slice("prompt:".length))
        : e.at === undefined
          ? undefined
          : starts.get(e.at);
      asked = e.timeMs;
      out.push({
        kind: "user",
        entry: record?.guest ? { ...e, guest: record.guest } : e,
        ...(record ? { turn: record.id } : {}),
      });
      continue;
    }
    if (e.kind === "compaction") {
      close();
      opened = true;
      record = e.at === undefined ? undefined : starts.get(e.at);
      asked = e.timeMs;
      out.push({ kind: "compaction", entry: e });
      continue;
    }
    if (e.kind === "interruption") {
      interrupted = true;
      // A turn stopped before it showed anything is still a turn.
      begin(e);
      continue;
    }
    if (e.kind === "usage") {
      if (turn) turn.usage = addUsage(turn.usage, e);
      else used = addUsage(used, e);
      continue;
    }
    begin(e).entries.push(e);
  }
  const last = turn;
  const lastAt = turnAt;
  const lastInterrupted = interrupted;
  close();
  if (!last) return out;
  if (
    s.elsewhere?.busy ||
    s.state === SessionState.RUNNING ||
    s.state === SessionState.CANCELLING
  ) {
    // Until the running turn shows something, the latest is one that ended.
    const start = runningTurnStart(s, records, base, epoch);
    if (start === undefined || lastAt === undefined || lastAt >= start) {
      last.state = "running";
      delete last.durationMs;
      delete last.endedMs;
    }
  } else if (!record && !lastInterrupted) {
    // The latest turn, its record not found: the session says how it ended.
    last.state = ended(s.lastTurn?.status) ?? last.state;
  }
  return out;
}

// runningSince is when the session's running turn started, if this Node
// runs it: its record, which has no outcome until it ends.
export function runningSince(s: Session, records: Turn[]): number | undefined {
  if (s.state === SessionState.IDLE || s.turns === 0n) return undefined;
  const r = records.find((r) => r.id === turnId(s.turns));
  return r && !r.outcome && r.startedMs ? Number(r.startedMs) : undefined;
}

// elsewhereSince is when the turn a process outside the Node runs began,
// as the Node saw it.
export function elsewhereSince(s: Session): number | undefined {
  return s.elsewhere?.busy && s.elsewhere.sinceMs ? Number(s.elsewhere.sinceMs) : undefined;
}

// duration words a length of time as the turn's title shows it.
export function duration(ms: number): string {
  const sec = Math.max(1, Math.round(ms / 1000));
  if (sec < 60) return `${formatNumber(sec)}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${formatNumber(min)}m ${formatNumber(sec % 60)}s`;
  return `${formatNumber(Math.floor(min / 60))}h ${formatNumber(min % 60)}m`;
}

// tokens words a count of tokens compactly: "1.2K".
export const tokens = numberFormat({ notation: "compact", maximumFractionDigits: 1 });

// callName names a call of a tool Vandra has no words for: the tool and
// its title, or the tool alone when the title only repeats it.
// An MCP tool is named by its tool and its server.
export function callName(tool: string, title: string): string {
  const mcp = mcpToolName(tool);
  const name = mcp ? t("tool.mcp", mcp) : tool;
  return title && title !== tool ? t("tool.call", { tool: name, title }) : name;
}

// clock words when a turn ended: the time of day if it was today, and the
// day before it otherwise, with the year only if it was not this one.
export function clock(ms: number, now = new Date()): string {
  const at = new Date(ms);
  if (at.toDateString() === now.toDateString())
    return at.toLocaleTimeString(getMessageLocale(), { timeStyle: "short" });
  return at.toLocaleString(getMessageLocale(), {
    month: "short",
    day: "numeric",
    ...(at.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }),
    hour: "numeric",
    minute: "2-digit",
  });
}

// startsTurn says whether a transcript entry begins a row: a user's
// message or a compaction, before which the conversation can be cut.
export function startsTurn(entry: Uint8Array): boolean {
  const kind = decodeItem(entry).kind;
  return (
    kind.case === "compaction" ||
    (kind.case === "user" && !kind.value.steer && !kind.value.attachedTo)
  );
}

// A search match names the message. The scroller knows the row it
// belongs to, which can be a whole turn for replies and steers.
export function messageRow(rows: Row[], item: string) {
  return rows.find((row) =>
    row.kind === "turn"
      ? row.entries.some((entry) => entry.id === item)
      : row.kind === "user" && row.entry.id === item,
  );
}

// forkPoint is the item a copy of the conversation through this turn
// keeps through: its last message from the agent, once written down.
export function forkPoint(row: Row & { kind: "turn" }): string | undefined {
  return row.entries.findLast((e) => e.kind === "message" && e.role === "agent" && !e.live)?.id;
}

// rewindPoint is where a session is taken back to, to edit the user's
// message at rows[i] (Row "user"): through the last its agent said before
// it, nothing if no turn came before, with the turn the message started.
// None if the preceding turn is not loaded, or has no agent message to keep
// through, as one stopped before it said anything.
export function rewindPoint(
  rows: Row[],
  i: number,
  base = 0n,
): { at: string; turn: string } | undefined {
  const row = rows[i];
  if (row?.kind !== "user") return undefined;
  const turn = row.turn ?? "";
  for (let j = i - 1; j >= 0; j--) {
    const before = rows[j]!;
    if (before.kind !== "turn") continue;
    const at = forkPoint(before);
    return at ? { at, turn } : undefined;
  }
  return base === 0n ? { at: "", turn } : undefined;
}

// The session can name the new native session before the log switches
// to its transcript. A rewound turn identifies the discarded log epoch.
export function turnRecords(rows: readonly { data: Uint8Array }[]) {
  const records: Turn[] = [];
  const discarded: Uint8Array[] = [];
  for (const row of rows) {
    const turn = decodeTurn(row.data);
    if (!turn.rewound) records.push(turn);
    else if (turn.epoch.length) discarded.push(turn.epoch);
  }
  return {
    records,
    isRewound: (epoch: Uint8Array) => discarded.some((previous) => sameBytes(previous, epoch)),
  };
}

// Keep showing only the original's retained prefix until the replacement
// log arrives. The cut can precede the loaded window.
export function keptByFork<T extends { id: string }>(
  items: T[],
  s: Pick<Session, "native" | "forkFrom" | "forkAt" | "rewinds">,
  rewoundLog = false,
): T[] {
  if (s.native && !rewoundLog) return items;
  if (!s.forkFrom || !s.forkAt) return s.rewinds && rewoundLog ? [] : items;
  const at = items.findIndex((it) => it.id === s.forkAt);
  return at < 0 ? [] : items.slice(0, at + 1);
}
