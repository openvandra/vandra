import {
  type Agent,
  type AutoApproval,
  type FileChange,
  type Guest,
  type Image,
  type Item,
  type Plan,
  PlanStatus,
  type Session,
  SessionState,
  TaskStatus,
  type ToolKind,
  type Turn,
  TurnStatus,
  turnId,
  type UnpricedReason,
  type WatchWake,
} from "@vandra/app";
import type { MessageKey } from "../shared/messages.ts";
import type { ComposerStatus } from "./SessionComposer.tsx";

// Entry is one item of the conversation. live entries are still being
// written or not yet handed to the agent; the others are at index at in
// the transcript view. timeMs is when the agent recorded it, if known; a
// tool's is its result's once there is one. A tool without a result has
// not finished, and never will if ended, its turn being over.
export type Entry = { guest?: Guest; id: string; live: boolean; at?: number; timeMs?: number } & (
  | {
      kind: "message";
      role: "user" | "agent";
      steer?: true;
      watch?: WatchWake;
      // viaToken is the name of the token it was sent with, for the reader
      // alone: the agent was given it as any message of its user's.
      viaToken?: string;
      text: string;
      // images and files are those the user sent with it: files by name.
      images?: ToolImage[];
      files?: string[];
    }
  | { kind: "reasoning"; text: string }
  // usage is what a request to the model used, counted by its turn: the
  // prompt read uncached, read from the cache and written to it, the
  // model it asked if the agent says, and its cost in dollars if priced:
  // estimated where at a reference's public prices; else why it is not.
  | {
      kind: "usage";
      input: number;
      cacheRead: number;
      cacheWrite: number;
      output: number;
      model: string;
      cost?: number;
      estimated?: true;
      unpriced?: UnpricedReason;
    }
  | {
      kind: "tool";
      callId: string;
      tool: string;
      title: string;
      toolKind: ToolKind;
      nodeTool?: string;
      durationMs?: number;
      input: string;
      inputTruncated: boolean;
      changes: FileChange[];
      result: ToolOutcome | undefined;
      ended: boolean;
    }
  | { kind: "compaction"; summary: string }
  // plan is the agent's plan as it stands after this item.
  | { kind: "plan"; steps: PlanStepNow[] }
  | { kind: "interruption" }
  | { kind: "notice"; text: string; error: boolean }
  // task is news of a task the agent left running in the background.
  | ({ kind: "task" } & TaskNews)
);

// TaskNews is what the agent was told of a background task: call is the
// id of the tool call that started it.
export interface TaskNews {
  task: string;
  call: string;
  status: "running" | "done" | "failed" | "stopped";
  summary: string;
  result: string;
  event: string;
  tokens: number;
  toolUses: number;
  durationMs: number;
}

export interface PlanStepNow {
  key: string;
  text: string;
  status: "pending" | "running" | "done";
}

interface ToolOutcome {
  error: boolean;
  output: string;
  truncated: boolean;
  images: ToolImage[];
  // task names the background task the call started, if any.
  task?: string;
  // running says the tool still runs: output is what it printed so far.
  running?: true;
}

// ToolImage is a picture a tool gave back, read by blob name; blob is
// empty while the Node does not hold it, until the turn ends.
export interface ToolImage {
  blob: string;
  mediaType: string;
  size: number;
  width: number;
  height: number;
  // name is the file's, for one an agent showed.
  name?: string;
  // at is, in a user's message, where it sits in the text, as a byte
  // offset into its UTF-8; unset before it.
  at?: number;
}

const toolImage = (im: Image): ToolImage => ({
  blob: im.blob,
  mediaType: im.mediaType,
  size: Number(im.size),
  width: im.width,
  height: im.height,
});

// attachedLine is how the Node names a file sent with a message, after its
// text, for the agent to read.
const attachedLine = /^\[Attached: (.+)\]$/;

// attached splits the names of the files the Node told the agent of off
// the end of a user's text.
export function attached(text: string): { text: string; files: string[] } {
  const lines = text.split("\n");
  let i = lines.length;
  while (i > 0 && attachedLine.test(lines[i - 1] ?? "")) i--;
  if (i === lines.length) return { text, files: [] };
  const files = lines.slice(i).map((l) => {
    const path = attachedLine.exec(l)?.[1] ?? "";
    return path.slice(path.lastIndexOf("/") + 1);
  });
  return { text: lines.slice(0, i).join("\n").replace(/\n+$/, ""), files };
}

type Projected =
  | Entry
  | { kind: "planChange"; id: string; at?: number; timeMs?: number; live: boolean; change: Plan }
  | {
      kind: "result";
      id: string;
      at?: number;
      timeMs?: number;
      callId: string;
      outcome: ToolOutcome;
    };

function entry(item: Item, live: boolean): Projected | undefined {
  const e = kind(item, live);
  if (e && item.atMs > 0n) e.timeMs = Number(item.atMs);
  return e;
}

function kind(item: Item, live: boolean): Projected | undefined {
  const { id } = item;
  switch (item.kind.case) {
    case "user": {
      const { text, files } = attached(item.kind.value.text);
      const images = item.kind.value.images.map((im) => ({
        ...toolImage(im),
        ...(im.at > 0 ? { at: im.at } : {}),
      }));
      return {
        kind: "message",
        id,
        role: "user",
        text,
        live,
        ...(item.kind.value.steer ? { steer: true as const } : {}),
        ...(images.length > 0 ? { images } : {}),
        ...(files.length > 0 ? { files } : {}),
      };
    }
    case "agent":
      return { kind: "message", id, role: "agent", text: item.kind.value.text, live };
    case "reasoning":
      return { kind: "reasoning", id, text: item.kind.value.text, live };
    case "usage": {
      const u = item.kind.value;
      return {
        kind: "usage",
        id,
        live,
        input: Number(u.input),
        cacheRead: Number(u.cacheRead),
        cacheWrite: Number(u.cacheWrite),
        output: Number(u.output),
        model: u.model,
        ...(u.priced
          ? { cost: u.cost, ...(u.estimated ? { estimated: true as const } : {}) }
          : { unpriced: u.unpriced }),
      };
    }
    case "toolCall": {
      const c = item.kind.value;
      return {
        kind: "tool",
        id,
        callId: c.callId,
        tool: c.tool,
        title: c.title,
        toolKind: c.kind,
        nodeTool: c.nodeTool,
        input: c.input,
        inputTruncated: c.inputTruncated,
        changes: c.changes,
        result: undefined,
        ended: false,
        live,
      };
    }
    case "toolResult": {
      const r = item.kind.value;
      return {
        kind: "result",
        id,
        callId: r.callId,
        outcome: {
          error: r.error,
          output: r.output,
          truncated: r.outputTruncated || r.outputHeadCut,
          images: r.images.map(toolImage),
          ...(r.task ? { task: r.task } : {}),
          ...(r.running ? { running: true as const } : {}),
        },
      };
    }
    case "compaction":
      return { kind: "compaction", id, summary: item.kind.value.summary, live };
    case "plan":
      return { kind: "planChange", id, change: item.kind.value, live };
    case "interruption":
      return { kind: "interruption", id, live };
    case "notice":
      return { kind: "notice", id, text: item.kind.value.text, error: item.kind.value.error, live };
    case "task": {
      const u = item.kind.value;
      return {
        kind: "task",
        id,
        live,
        task: u.task,
        call: u.call,
        status: taskStatus[u.status] ?? "running",
        summary: u.summary,
        result: u.result,
        event: u.event,
        tokens: Number(u.tokens),
        toolUses: Number(u.toolUses),
        durationMs: Number(u.durationMs),
      };
    }
  }
  return undefined;
}

const taskStatus: Record<TaskStatus, TaskNews["status"]> = {
  [TaskStatus.UNSPECIFIED]: "running",
  [TaskStatus.COMPLETED]: "done",
  [TaskStatus.FAILED]: "failed",
  [TaskStatus.STOPPED]: "stopped",
};

type TurnPrompt = Entry & { kind: "message"; role: "user"; at: number; recorded?: true };

// steerOf is the text of a user's item as a steer gives it.
const steerOf = (it: Item) => (it.kind.case === "user" ? attached(it.kind.value.text).text : "");

// tokenSteers marks, among items (the user's in a turn, in order), each
// one its record says was given to it with a token: in the order given,
// the next with its text. recorded, the item of the turn's prompt, is none.
export function tokenSteers(
  t: Pick<Turn, "tokenSteers">,
  items: Item[],
  recorded: Item | undefined,
): Map<string, string> {
  const marks = new Map<string, string>();
  let from = 0;
  for (const s of t.tokenSteers) {
    const k = items.findIndex(
      (it, j) => j >= from && it !== recorded && !marks.has(it.id) && steerOf(it) === s.text,
    );
    if (k < 0) continue;
    marks.set(items[k]!.id, s.viaToken?.name ?? "");
    from = k + 1;
  }
  return marks;
}

// turnPrompts fills in a Node turn's prompt before it is recorded, or
// associates its watch metadata with the real item once it is available.
export function turnPrompts(
  s: Session,
  records: Turn[],
  live: Item[],
  base: bigint,
  epoch: Uint8Array,
  transcript: Item[] = [],
): TurnPrompt[] {
  const prompts: TurnPrompt[] = [];
  const latest = records
    .filter((t) => !t.external)
    .map((t) => t.id)
    .sort()
    .at(-1);
  for (const t of records) {
    if (t.external || (!t.prompt && t.attachments.length === 0)) continue;
    const n = BigInt(`0x${t.id}`);
    // A turn the session's row has yet to count runs, the last one, until
    // its record says how it ended: the two rows come apart.
    const running =
      !t.outcome &&
      (s.turns < n ? t.id === latest : s.state !== SessionState.IDLE && s.turns === n);
    if (!t.outcome && !running) continue;
    // Not begun, it has no place in the transcript yet: after all of it.
    const begun = t.startedMs !== 0n;
    if (begun && (!sameBytes(t.epoch, epoch) || t.start < base)) continue;
    if (!begun && !running && (!sameBytes(t.epoch, epoch) || t.end === undefined || t.end < base))
      continue;
    const at = begun
      ? Number(t.start - base)
      : t.outcome
        ? Number(t.end! - base)
        : Number.MAX_SAFE_INTEGER;
    // Abandoned turns have no end; the next turn still bounds their user items.
    let end = t.end;
    if (end === undefined) {
      for (const next of records) {
        if (
          next.id <= t.id ||
          next.startedMs === 0n ||
          !sameBytes(next.epoch, t.epoch) ||
          next.start < t.start
        )
          continue;
        if (end === undefined || next.start < end) end = next.start;
      }
    }
    // A turn row can arrive before the transcript it says was recorded.
    // Use its prompt until the corresponding user item is here, then show it once.
    // Inspect only this turn's range. A full scan per turn makes editing
    // in a long transcript quadratic on every session update.
    const users: Item[] = [];
    if (begun) {
      const until =
        end === undefined ? transcript.length : Math.min(Number(end - base), transcript.length);
      for (let i = at; i < until; i++) {
        const it = transcript[i]!;
        if (it.kind.case !== "user" || it.kind.value.attachedTo) continue;
        users.push(it);
        if (!t.tokenSteers.length) break;
      }
    }
    const recorded =
      users[0] ??
      (running &&
        live.find(
          (it) =>
            it.kind.case === "user" &&
            (!t.watch || (!it.kind.value.attachedTo && it.kind.value.text === t.prompt)),
        ));
    if (running && t.tokenSteers.length) {
      for (const it of live) if (it.kind.case === "user") users.push(it);
    }
    for (const [id, viaToken] of tokenSteers(t, users, recorded || undefined)) {
      prompts.push({
        kind: "message",
        id,
        role: "user",
        recorded: true,
        viaToken,
        text: "",
        live: running,
        at: 0,
      });
    }
    if (recorded && !t.watch && !t.viaToken) continue;
    const images = t.attachments.flatMap((a) => (a.image ? [toolImage(a.image)] : []));
    const files = t.attachments.filter((a) => !a.image).map((a) => a.name);
    prompts.push({
      kind: "message",
      id: recorded ? recorded.id : `prompt:${t.id}`,
      role: "user",
      ...(recorded ? { recorded: true } : {}),
      ...(t.watch ? { watch: t.watch } : {}),
      ...(t.guest ? { guest: t.guest } : {}),
      ...(t.viaToken ? { viaToken: t.viaToken.name } : {}),
      text: t.prompt,
      live: running,
      at,
      ...(images.length > 0 ? { images } : {}),
      ...(files.length > 0 ? { files } : {}),
    });
  }
  return prompts;
}

// approvals are the notes, by tool call, of the permission requests the
// Node approved itself in records' turns, as say words them.
export function approvals(records: Turn[], say: (a: AutoApproval) => string): Map<string, string> {
  const out = new Map<string, string>();
  for (const r of records) for (const a of r.approved) if (a.call) out.set(a.call, say(a));
  return out;
}

// withoutMention is text without the mention ("@path") of a file shown
// with it instead.
export function withoutMention(text: string, mention: string): string {
  const at = text.indexOf(mention);
  if (at < 0 || /\S/.test(text[at + mention.length] ?? " ")) return text;
  return `${text.slice(0, at).trimEnd()} ${text.slice(at + mention.length).trimStart()}`.trim();
}

// conversation merges the transcript, items still streaming and a prompt
// not yet delivered. A transcript item replaces an earlier one with its id,
// and wins over a live item with its id. Images the agent read for a
// message that mentioned them join it, in place of the mention. A tool's result joins its call by
// call id, so a call or result seen both live and in the transcript shows
// once, the transcript's first. turnStart is the index in transcript where
// the running turn began, if known: calls before it belong to ended turns.
export function conversation(
  transcript: Item[],
  live: Item[],
  pending: string,
  turnStart?: number,
  pendingFiles: string[] = [],
  prompts: TurnPrompt[] = [],
  approved: ReadonlyMap<string, string> = new Map(),
): Entry[] {
  const byId = new Map<string, Projected>();
  const watches = new Map<string, WatchWake>();
  const tokens = new Map<string, string>();
  for (const p of prompts) {
    if (p.recorded && p.watch) watches.set(p.id, p.watch);
    if (p.recorded && p.viaToken !== undefined) tokens.set(p.id, p.viaToken);
  }
  // joined maps the parts of a message the agent read afterwards to it.
  const joined = new Map<string, string>();
  for (const [i, it] of transcript.entries()) {
    if (it.kind.case === "user" && it.kind.value.attachedTo) {
      const to = joined.get(it.kind.value.attachedTo) ?? it.kind.value.attachedTo;
      const target = byId.get(to);
      if (target?.kind === "message" && target.role === "user") {
        joined.set(it.id, to);
        target.text = withoutMention(target.text, it.kind.value.text);
        target.images = [...(target.images ?? []), ...it.kind.value.images.map(toolImage)];
        continue;
      }
    }
    const e = entry(it, false);
    if (!e) continue;
    e.at = i;
    attachWatch(e, watches, tokens);
    if (e.kind === "tool") e.ended = turnStart !== undefined && i < turnStart;
    byId.set(e.id, e);
  }
  const all: Projected[] = [];
  const waiting = prompts.filter((p) => !p.recorded).values();
  let prompt = waiting.next().value;
  for (const e of byId.values()) {
    while (prompt && e.at !== undefined && prompt.at <= e.at) {
      all.push(prompt);
      prompt = waiting.next().value;
    }
    all.push(e);
  }
  if (prompt) all.push(prompt, ...waiting);
  for (const it of live) {
    const e = byId.has(it.id) ? undefined : entry(it, true);
    if (e) {
      attachWatch(e, watches, tokens);
      all.push(e);
    }
  }
  const results = new Map<string, Projected & { kind: "result" }>();
  for (const e of all) {
    if (e.kind === "result" && !results.has(e.callId)) results.set(e.callId, e);
  }
  const calls = new Set<string>();
  const out: Entry[] = [];
  let plan: PlanNow = [];
  for (const e of all) {
    if (e.kind === "result") continue;
    if (e.kind === "planChange") {
      const { change, ...rest } = e;
      plan = applyPlan(plan, change, e.id);
      out.push({
        ...rest,
        kind: "plan",
        steps: plan.map(({ key, text, status }) => ({ key, text, status })),
      });
      continue;
    }
    if (e.kind === "tool") {
      if (calls.has(e.callId)) continue;
      calls.add(e.callId);
      const r = results.get(e.callId);
      const timeMs = r?.timeMs ?? e.timeMs;
      out.push({
        ...e,
        result: r?.outcome,
        ...(timeMs === undefined ? {} : { timeMs }),
        ...(r?.timeMs !== undefined && e.timeMs !== undefined && r.timeMs >= e.timeMs
          ? { durationMs: r.timeMs - e.timeMs }
          : {}),
      });
      const note = approved.get(e.callId);
      if (note)
        out.push({
          kind: "notice",
          id: `approved:${e.callId}`,
          text: note,
          error: false,
          live: e.live,
        });
      continue;
    }
    out.push(e);
  }
  if (pending || pendingFiles.length > 0)
    out.push({
      kind: "message",
      id: "pending",
      role: "user",
      text: pending,
      live: true,
      ...(pendingFiles.length > 0 ? { files: pendingFiles } : {}),
    });
  return out;
}

// attachWatch gives a user's item what its turn's record says of it: the
// watch it delivered, the token it was sent with.
function attachWatch(
  entry: Projected,
  watches: ReadonlyMap<string, WatchWake>,
  tokens: ReadonlyMap<string, string>,
) {
  if (entry.kind !== "message" || entry.role !== "user") return;
  const watch = watches.get(entry.id);
  if (watch) entry.watch = watch;
  const viaToken = tokens.get(entry.id);
  if (viaToken !== undefined) entry.viaToken = viaToken;
}

type PlanNow = (PlanStepNow & { id: string })[];

// applyPlan is the plan after a change: a whole plan replaces the one
// before; otherwise each step edits the step with its id, or adds it.
function applyPlan(now: PlanNow, change: Plan, itemId: string): PlanNow {
  if (change.whole)
    return change.steps.map((s, i) => ({
      key: s.id || `${itemId}:${i}`,
      id: s.id,
      text: s.text,
      status: stepStatus(s.status) ?? "pending",
    }));
  let next = now;
  for (const s of change.steps) {
    const i = s.id ? next.findIndex((n) => n.id === s.id) : -1;
    if (s.status === PlanStatus.DELETED) {
      if (i >= 0) next = next.toSpliced(i, 1);
      continue;
    }
    const status = stepStatus(s.status);
    const old = next[i];
    if (old)
      next = next.with(i, { ...old, text: s.text || old.text, status: status ?? old.status });
    else if (s.id && s.text)
      next = [...next, { key: s.id, id: s.id, text: s.text, status: status ?? "pending" }];
  }
  return next;
}

const stepStatus = (s: PlanStatus): PlanStepNow["status"] | undefined =>
  s === PlanStatus.PENDING
    ? "pending"
    : s === PlanStatus.IN_PROGRESS
      ? "running"
      : s === PlanStatus.COMPLETED
        ? "done"
        : undefined;

export function composerStatus(s: Session): ComposerStatus {
  if (s.retry) return "running";
  switch (s.state) {
    case SessionState.RUNNING:
      return "running";
    case SessionState.CANCELLING:
      return "stopping";
    default:
      return "ready";
  }
}

// A message sent while a turn runs waits in the Node's queue; the Node
// alone says when it has no room. None goes while a process outside the
// Node runs the session.
export const canSend = (s: Session, text: string, files = 0) =>
  (text.trim() !== "" || files > 0) && !s.elsewhere;
export const canCancel = (s: Session) => s.state === SessionState.RUNNING || !!s.retry;

// runningTurnStart finds where in a log view starting at base, under epoch,
// session s's running turn began, as the Node says: from the session's
// turn records, or for one a process outside the Node runs, from when the
// Node saw it busy.
export function runningTurnStart(
  s: Session,
  turns: Turn[],
  base: bigint,
  epoch: Uint8Array,
): number | undefined {
  const away = s.elsewhere;
  if (away?.busy) {
    if (away.start === undefined || !sameBytes(away.epoch, epoch) || away.start < base)
      return undefined;
    return Number(away.start - base);
  }
  if (s.state === SessionState.IDLE || s.turns === 0n) return undefined;
  const t = turns.find((t) => t.id === turnId(s.turns));
  if (!t || t.outcome || !sameBytes(t.epoch, epoch) || t.start < base) return undefined;
  return Number(t.start - base);
}

// compacting says whether s's running turn compacts its context, asked
// for as a command, rather than answers a prompt.
export function compacting(s: Session, turns: Turn[]): boolean {
  if (s.state !== SessionState.RUNNING || s.turns === 0n) return false;
  const t = turns.find((t) => t.id === turnId(s.turns));
  return !!t && !t.outcome && t.compaction;
}

const sameBytes = (a: Uint8Array, b: Uint8Array) =>
  a.length === b.length && a.every((x, i) => x === b[i]);

// turnNotice explains how the last turn ended, unless it simply completed:
// failed says it went wrong rather than was stopped.
export function turnNotice(
  s: Session,
): { key: MessageKey; error: string; failed: boolean } | undefined {
  if (s.retry || s.state !== SessionState.IDLE || !s.lastTurn) return undefined;
  const error = s.lastTurn.error;
  switch (s.lastTurn.status) {
    case TurnStatus.CANCELLED:
      return { key: "turn.cancelled", error, failed: false };
    case TurnStatus.FAILED:
      return { key: "turn.failed", error, failed: true };
    case TurnStatus.INTERRUPTED:
      return { key: "turn.interrupted", error, failed: true };
  }
  return undefined;
}

// defaultAgent picks the agent new sessions run with until the user can
// choose one: the first by id, so every client picks the same.
export const defaultAgent = (agents: Agent[]) => agents.map((a) => a.id).sort()[0];
