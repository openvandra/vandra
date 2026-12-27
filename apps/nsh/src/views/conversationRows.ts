import { type Request, type Session, type SessionUsage, usageId } from "@vandra/app";
import type { ConversationStatusMarkStatus as ConversationStatus } from "agentui/native";
import { awaited, conversationStatus } from "./conversationStatus.ts";
import { t } from "./messages.ts";

export type ConversationRow = {
  session: Session;
  status?: ConversationStatus;
  active: number;
  cost?: number;
  unpriced: boolean;
};
export type ConversationGroup = {
  key: "now" | "today" | "yesterday" | "earlier";
  rows: ConversationRow[];
};

// An entry is replaced when it changes, so what is worked out from one holds.
const known = new WeakMap<SessionUsage, { id: string; cost?: number; unpriced: boolean }>();
function factsOf(entry: SessionUsage) {
  const held = known.get(entry);
  if (held) return held;
  const priced = entry.models.every((model) => Number.isFinite(model.cost) && model.cost >= 0);
  const facts = {
    id: usageId(entry.agent, entry.native),
    cost: priced ? entry.models.reduce((sum, model) => sum + model.cost, 0) : undefined,
    unpriced: entry.models.some((model) => model.unpriced > 0n),
  };
  known.set(entry, facts);
  return facts;
}

export function conversationRows(
  sessions: readonly Session[],
  requests: readonly Request[],
  usage: readonly SessionUsage[],
  sorted = true,
): ConversationRow[] {
  const waiting = awaited(requests);
  const byId = new Map(usage.map((entry) => [factsOf(entry).id, entry]));
  const rows = sessions.map((session) => {
    const used = session.native ? byId.get(usageId(session.agent, session.native)) : undefined;
    const facts = used && factsOf(used);
    return {
      session,
      status: conversationStatus(session, waiting),
      active: Math.max(Number(session.createdMs), Number(used?.updatedMs ?? 0n)),
      cost: facts?.cost,
      unpriced: !!facts?.unpriced,
    };
  });
  return sorted ? rows.sort((a, b) => b.active - a.active) : rows;
}

export function conversationGroups(
  rows: readonly ConversationRow[],
  now: number,
): ConversationGroup[] {
  const day = new Date(now);
  day.setHours(0, 0, 0, 0);
  const today = day.getTime();
  day.setDate(day.getDate() - 1);
  const yesterday = day.getTime();
  const groups: ConversationGroup[] = [
    { key: "now", rows: rows.filter((row) => !!row.status) },
    { key: "today", rows: rows.filter((row) => !row.status && row.active >= today) },
    {
      key: "yesterday",
      rows: rows.filter((row) => !row.status && row.active < today && row.active >= yesterday),
    },
    { key: "earlier", rows: rows.filter((row) => !row.status && row.active < yesterday) },
  ];
  return groups.filter((group) => group.rows.length > 0);
}

export function costLabel(row: Pick<ConversationRow, "cost" | "unpriced">): string | null {
  if (row.cost === undefined) return null;
  const amount = row.cost > 0 && row.cost < 0.01 ? "<$0.01" : `$${row.cost.toFixed(2)}`;
  return row.unpriced ? `${amount} + ${t("usage.unpricedLabel")}` : amount;
}

export function relativeActivity(ms: number, now: number): string {
  const seconds = Math.max(0, Math.floor((now - ms) / 1000));
  const units = [
    { name: "time.year", size: 365 * 86400 },
    { name: "time.month", size: 30 * 86400 },
    { name: "time.week", size: 7 * 86400 },
    { name: "time.day", size: 86400 },
    { name: "time.hour", size: 3600 },
    { name: "time.minute", size: 60 },
  ] as const;
  const unit = units.find((entry) => seconds >= entry.size);
  if (!unit) return t("time.now");
  const count = Math.floor(seconds / unit.size);
  return `${count} ${t(unit.name)}${count === 1 ? "" : "s"} ${t("time.ago")}`;
}
