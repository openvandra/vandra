import type { Pairing, PastSession, Session, SessionUsage } from "./gen/vandra/app/v1/app_pb.ts";

export interface NodeIdentity {
  key: string;
  name: string;
  // os is the Node's operating system, as its roster record names it.
  os?: string | undefined;
}

export interface NodeRows<T> {
  node: NodeIdentity;
  rows: T[];
}

export interface NodeRow<T> {
  id: string;
  node: NodeIdentity;
  row: T;
}

export const scopedId = (node: string, id: string): string => `${node}:${id}`;

// Display ids are scoped; commands keep the original row's id.
export function mergeRows<T extends { id: string }>(sources: NodeRows<T>[]): NodeRow<T>[] {
  return sources.flatMap(({ node, rows }) =>
    rows.map((row) => ({
      id: scopedId(node.key, row.id),
      node,
      row,
    })),
  );
}

// History and usage supply activity for native sessions, kept as active. Sessions the agent
// has not recorded yet fall back to when the Node created them.
export function mergeSessions(
  sources: (NodeRows<Session> & { history: PastSession[]; usage: SessionUsage[] })[],
): (NodeRow<Session> & { active: bigint })[] {
  const activity = new Map<string, bigint>();
  for (const { node, rows, history, usage } of sources) {
    const byNative = new Map(history.map((h) => [`${h.agent}:${h.native}`, h.updatedMs]));
    const usageByNative = new Map(usage.map((u) => [`${u.agent}:${u.native}`, u.updatedMs]));
    for (const row of rows) {
      const updated = row.native ? (byNative.get(`${row.agent}:${row.native}`) ?? 0n) : 0n;
      let latest = row.createdMs;
      if (updated > latest) latest = updated;
      const used = row.native ? (usageByNative.get(`${row.agent}:${row.native}`) ?? 0n) : 0n;
      if (used > latest) latest = used;
      activity.set(scopedId(node.key, row.id), latest);
    }
  }
  return mergeRows(sources)
    .map((row) => ({ ...row, active: activity.get(row.id)! }))
    .sort((a, b) =>
      a.active > b.active ? -1 : a.active < b.active ? 1 : a.id.localeCompare(b.id),
    );
}

export function mergePairings(sources: NodeRows<Pairing>[], now: number): NodeRow<Pairing>[] {
  return mergeRows(sources)
    .filter(({ row }) => row.expiresMs > BigInt(now))
    .sort((a, b) =>
      a.row.startedMs < b.row.startedMs
        ? -1
        : a.row.startedMs > b.row.startedMs
          ? 1
          : a.id.localeCompare(b.id),
    );
}
