import { type Ask, MessageStatus as AskStatus } from "@vandra/app";
import { createContext, useMemo, useRef } from "react";
import type { MessageParty } from "./messageEnvelope.ts";
import type { TaskNews } from "./model.ts";
import type { MessageStatus } from "./nodeTool.ts";
import type { Row } from "./turns.ts";

// Tasks are how the conversation's background work stands. running are
// the tool calls the Node says left a task running; news, the latest the
// agent was told of each task, by its call, which may come turns later;
// asks, how the Node says the asks it sent stand, by message id; and
// sending, the same by the tool call that sent each, with whom it asked.
export interface Tasks {
  running: ReadonlySet<string>;
  news: ReadonlyMap<string, TaskNews>;
  asks: ReadonlyMap<string, MessageStatus>;
  sending: ReadonlyMap<string, AskNow>;
}

// AskNow is how an ask stands, and whom it asked.
export interface AskNow {
  status: MessageStatus;
  target?: MessageParty;
}

export const TasksContext = createContext<Tasks>({
  running: new Set(),
  news: new Map(),
  asks: new Map(),
  sending: new Map(),
});

const askStatus: Partial<Record<AskStatus, MessageStatus>> = {
  [AskStatus.QUEUED]: "queued",
  [AskStatus.DELIVERED]: "working",
  [AskStatus.REPLIED]: "replied",
  [AskStatus.FAILED]: "failed",
  [AskStatus.REFUSED]: "refused",
};

export const noAsksSent: readonly Ask[] = [];

// askStatuses are how asks stand, by message id, as a step shows them.
function askStatuses(asks: readonly Ask[]): ReadonlyMap<string, MessageStatus> {
  const out = new Map<string, MessageStatus>();
  for (const a of asks) {
    const s = askStatus[a.status];
    if (s) out.set(a.message, s);
  }
  return out;
}

// taskNews indexes the latest news of each task by the call that started
// it, as the Node names it. An update while it runs (a watch's event) does
// not hide that it ended.
export function taskNews(rows: readonly Row[]): ReadonlyMap<string, TaskNews> {
  const out = new Map<string, TaskNews>();
  for (const row of rows) {
    if (row.kind !== "turn") continue;
    for (const e of row.entries) {
      if (e.kind !== "task") continue;
      const call = e.call;
      if (!call) continue;
      const had = out.get(call);
      if (e.status === "running" && had && had.status !== "running") continue;
      out.set(call, e);
    }
  }
  return out;
}

// sameNews says whether two indexes hold the same news, so a view need not
// change for an index built again.
function sameNews(a: ReadonlyMap<string, TaskNews>, b: ReadonlyMap<string, TaskNews>): boolean {
  if (a.size !== b.size) return false;
  for (const [call, news] of a) if (b.get(call) !== news) return false;
  return true;
}

// callState is how call stands: running while the Node says its task
// runs; else as news of its task's end says; else as its own result does.
export function callState<S extends string>(
  tasks: Tasks,
  call: string,
  own: S,
): S | "running" | "done" | "error" {
  if (tasks.running.has(call)) return "running";
  const news = tasks.news.get(call);
  if (!news || news.status === "running") return own;
  return news.status === "failed" ? "error" : "done";
}

// askCalls are how asks stand, by the tool call that sent each.
export function askCalls(asks: readonly Ask[]): ReadonlyMap<string, AskNow> {
  const out = new Map<string, AskNow>();
  for (const a of asks) {
    const status = askStatus[a.status];
    if (!a.call || !status) continue;
    out.set(a.call, { status, ...(a.target ? { target: a.target } : {}) });
  }
  return out;
}

// useTasks is how rows' tasks stand, given the calls the Node says still
// run; the same while neither changes, so the turns that read it render
// again only for news.
export function useTasks(
  rows: readonly Row[],
  running: readonly string[],
  asks: readonly Ask[],
): Tasks {
  const kept = useRef<ReadonlyMap<string, TaskNews>>(new Map());
  const news = useMemo(() => {
    const next = taskNews(rows);
    if (!sameNews(kept.current, next)) kept.current = next;
    return kept.current;
  }, [rows]);
  const held = useRef<ReadonlySet<string>>(new Set());
  const set = useMemo(() => {
    const same = held.current.size === running.length && running.every((c) => held.current.has(c));
    if (!same) held.current = new Set(running);
    return held.current;
  }, [running]);
  const statuses = useMemo(() => askStatuses(asks), [asks]);
  const sending = useMemo(() => askCalls(asks), [asks]);
  return useMemo(
    () => ({ running: set, news, asks: statuses, sending }),
    [set, news, statuses, sending],
  );
}
