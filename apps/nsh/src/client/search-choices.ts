import type { PastSession, Project, Session } from "@vandra/app";
import { type SearchFound, searchFound } from "../shared/searchFound.ts";
import { withArchived } from "./archived-sessions.ts";
import type { Snapshot } from "./client.ts";
import { replacements } from "./list-updates.ts";
import { navigation } from "./navigation.ts";
import { projectNames } from "./project-names.ts";

// SearchMachine is what search reads of one machine: its own conversations
// and projects, and its agents' history where it is mirrored.
export type SearchMachine = {
  key: string;
  name: string;
  sessions: readonly Session[];
  projects: readonly Project[];
  history?: readonly PastSession[];
};

// SearchProject is a project search can find: listed in the sidebar, or
// known only from the agents' history, which choosing adds.
export type SearchProject = {
  id: string;
  node: { key: string; name: string };
  path: string;
  name: string;
  hint?: string;
  active: number;
  listed: boolean;
};

// searchProjects are every machine's projects, as the sidebar lists them,
// then the folders its agents worked in that it does not, each named apart
// from the others with the same folder name.
export function searchProjects(
  machines: readonly SearchMachine[],
  includeHidden = false,
): SearchProject[] {
  const rows = machines.flatMap((machine) => {
    const listed = navigation(machine.sessions, machine.projects).projects;
    const known = new Map(listed.map((p) => [p.path, p.active]));
    const past = new Map<string, number>();
    if (includeHidden) {
      for (const project of machine.projects) {
        if (project.hidden && !known.has(project.path)) past.set(project.path, 0);
      }
    }
    for (const h of withArchived(machine.history ?? [], machine.sessions)) {
      const path = h.checkout || h.cwd;
      if (!h.cwd || h.home || h.gone) continue;
      if (known.has(path)) known.set(path, Math.max(known.get(path)!, Number(h.updatedMs)));
      else past.set(path, Math.max(past.get(path) ?? 0, Number(h.updatedMs)));
    }
    const node = { key: machine.key, name: machine.name };
    return [
      ...[...known].map(([path, active]) => ({ node, path, active, listed: true })),
      ...[...past].map(([path, active]) => ({ node, path, active, listed: false })),
    ].map((row) => ({ ...row, id: `${machine.key}:${row.path}` }));
  });
  const names = projectNames(rows);
  return rows.map((row) => {
    const { name, hint } = names.get(row.id)!;
    return { ...row, name, ...(hint ? { hint } : {}) };
  });
}

type Result = SearchFound<SearchProject>;
type Matches = Result["machines"][number]["conversations"];
type Index = {
  machines: readonly SearchMachine[];
  projects: SearchProject[];
  here: string;
  query: string;
  untitled: string;
};
const indexes = new WeakMap<Result, Index>();

function projectChanged(a: Session, b: Session) {
  return (
    a.id !== b.id ||
    a.unlisted !== b.unlisted ||
    a.cwd !== b.cwd ||
    a.checkout !== b.checkout ||
    a.scratch !== b.scratch ||
    a.home !== b.home ||
    a.createdMs !== b.createdMs
  );
}

function matches(
  machine: SearchMachine,
  query: string,
  untitled: string,
  previous?: Matches,
  edits?: ReturnType<typeof replacements<Session>>,
): Matches {
  const match = (s: Session) =>
    !s.unlisted && (s.title || untitled).toLocaleLowerCase().includes(query);
  const entry = (session: Session) => ({ id: `${machine.key}:${session.id}`, session });
  if (previous && edits) {
    let next = previous;
    for (const { before, after } of edits) {
      const was = match(before),
        now = match(after);
      if (!was && !now) continue;
      if (next === previous) next = previous.slice();
      if (was) {
        const pos = next.findIndex((row) => row.session.id === before.id);
        if (pos < 0) continue; // An empty query has only the six most recent entries.
        if (!now) next.splice(pos, 1);
        else next[pos] = entry(after);
      } else {
        let lo = 0,
          hi = next.length;
        while (lo < hi) {
          const mid = (lo + hi) >>> 1;
          const other = next[mid]!.session;
          if (
            other.createdMs > after.createdMs ||
            (other.createdMs === after.createdMs &&
              machine.sessions.findIndex((s) => s.id === other.id) <
                machine.sessions.indexOf(after))
          )
            lo = mid + 1;
          else hi = mid;
        }
        next.splice(lo, 0, entry(after));
      }
    }
    return next;
  }
  const rows = machine.sessions.filter(match).sort((a, b) => Number(b.createdMs - a.createdMs));
  return (query ? rows : rows.slice(0, 6)).map(entry);
}

// The project catalog (including disambiguated names across machines)
// survives keystrokes. A title edit changes only that machine's matches.
export function workspaceFound(
  machines: readonly SearchMachine[],
  here: string,
  text: string,
  untitled: string,
  previous?: Result,
): Result {
  const query = text.trim();
  const old = previous && indexes.get(previous);
  const edits = machines.map((m, i) => {
    const before = old?.machines[i];
    if (
      !before ||
      before.key !== m.key ||
      before.name !== m.name ||
      before.projects !== m.projects ||
      before.history !== m.history
    )
      return undefined;
    const changes = replacements(before.sessions, m.sessions);
    if (
      !changes ||
      changes.some(
        ({ before: a, after: b }) =>
          projectChanged(a, b) ||
          (m.projects.some((p) => p.hidden && p.path === (a.checkout || a.cwd)) &&
            (a.activeMs !== b.activeMs ||
              a.state !== b.state ||
              a.elsewhere?.busy !== b.elsewhere?.busy)),
      )
    )
      return undefined;
    return changes;
  });
  const stable =
    old && old.machines.length === machines.length && edits.every((e) => e !== undefined);
  const projects = stable ? old.projects : searchProjects(machines);
  const same =
    stable && old.here === here && old.query === query && old.untitled === untitled && previous;
  const groups =
    same ||
    searchFound(
      projects,
      [],
      text,
      here,
      machines.map((m) => m.key),
      (s) => s.title || untitled,
    );
  const result: Result = { path: groups.path, machines: [] };
  const order = [...machines.keys()].sort(
    (a, b) => Number(machines[b]!.key === here) - Number(machines[a]!.key === here),
  );
  for (const i of order) {
    const m = machines[i]!;
    if (!query && here && m.key !== here) continue;
    const group = groups.machines.find((g) => g.node === m.key);
    const changes = edits[i];
    const conversations =
      same && changes?.length === 0
        ? (group?.conversations ?? [])
        : matches(
            m,
            query.toLocaleLowerCase(),
            untitled,
            same ? (group?.conversations ?? []) : undefined,
            changes,
          );
    if (!group?.projects.length && !conversations.length) continue;
    result.machines.push(
      group && conversations === group.conversations
        ? group
        : { node: m.key, projects: group?.projects ?? [], conversations },
    );
  }
  indexes.set(result, { machines: machines.slice(), here, query, projects, untitled });
  return result;
}

const emptyHistory: PastSession[] = [];

// searchMachines are the Network's machines as search reads them, here's
// first, then as the sidebar has them, with whether each is connected.
export function searchMachines(
  state: Pick<
    Snapshot,
    "nodeId" | "nodeName" | "connected" | "sessions" | "projects" | "sidebarNodes" | "topology"
  >,
  history: ReadonlyMap<string, readonly PastSession[]>,
): (SearchMachine & { connected: boolean })[] {
  const reached = new Set(
    state.topology.filter((m) => m.connection === "connected").map((m) => m.id),
  );
  return [
    {
      key: state.nodeId,
      name: state.nodeName,
      sessions: state.sessions,
      projects: state.projects,
      connected: state.connected,
    },
    ...state.sidebarNodes.map((node) => ({
      key: node.key,
      name: node.name,
      sessions: node.sessions,
      projects: node.projects,
      connected: reached.has(node.key),
    })),
  ].map((m) => ({ ...m, history: history.get(m.key) ?? emptyHistory }));
}
