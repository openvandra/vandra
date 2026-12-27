import type { Session } from "@vandra/app";
import { looksAbsolute } from "../../../web/src/sessions/folders.ts";
import { type MatchedProject, visibleProjects } from "./projectMatch.ts";
import { titleHas } from "./searchHits.ts";

// shown is how many of a kind show before the reader types.
const shown = 6;

// MachineFound is what a search finds on one machine.
export type MachineFound<R> = {
  node: string;
  projects: R[];
  conversations: { id: string; session: Session }[];
};

export type SearchFound<R> = {
  // machines are those with finds: node's first, then as order has them.
  machines: MachineFound<R>[];
  // path is a folder typed to add on node, no project's yet.
  path: string;
};

// searchFound is what a search finds, by machine: projects, those only in
// the agents' history too, by name or path, and conversations by title as
// title names them, the latest first; on every machine, or before the
// reader types, the latest few on node. A conversation's id starts with
// its machine's key and a colon. A typed path no project has is a folder
// to add on node.
export function searchFound<R extends MatchedProject>(
  rows: R[],
  sessions: { id: string; row: Session }[],
  text: string,
  node: string,
  order: readonly string[],
  title: (s: Session) => string,
): SearchFound<R> {
  const query = text.trim();
  const on = query ? "" : node;
  const projects = visibleProjects(rows, query, on, "recent");
  const conversations = sessions
    .filter(({ id, row }) => (!on || id.startsWith(`${on}:`)) && !row.unlisted)
    .filter(({ row }) => titleHas(title(row), query))
    .sort((a, b) => Number(b.row.createdMs - a.row.createdMs))
    .map(({ id, row }) => ({ id, session: row }));
  const keys = [node, ...order.filter((k) => k !== node)];
  for (const key of [
    ...projects.map((p) => p.node.key),
    ...conversations.map((c) => c.id.slice(0, c.id.indexOf(":"))),
  ])
    if (!keys.includes(key)) keys.push(key);
  const machines = keys
    .map((key) => ({
      node: key,
      projects: projects.filter((p) => p.node.key === key),
      conversations: conversations.filter((c) => c.id.startsWith(`${key}:`)),
    }))
    .map((m) =>
      query
        ? m
        : {
            ...m,
            projects: m.projects.slice(0, shown),
            conversations: m.conversations.slice(0, shown),
          },
    )
    .filter((m) => m.projects.length + m.conversations.length > 0);
  const typed = query.startsWith("~") || looksAbsolute(query);
  return {
    machines,
    path: typed && !rows.some((r) => r.node.key === node && r.path === query) ? query : "",
  };
}
