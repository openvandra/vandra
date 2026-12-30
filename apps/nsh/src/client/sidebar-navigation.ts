import { decodeId, type Project, parseUri, type Request, type Session } from "@vandra/app";
import { replacements } from "./list-updates.ts";
import { compareId, compareSessions, latest, navigation, sessionRow } from "./navigation.ts";
import type { NetworkStore } from "./network-store.ts";
import type { SidebarNode } from "./sidebar-catalog.ts";
import type { SeenChange, SidebarSeenStore } from "./sidebar-seen.ts";

const navCache = new WeakMap<
  readonly Session[],
  {
    projects: readonly Project[];
    requests: readonly Request[];
    value: ReturnType<typeof navigation>;
  }
>();
function cachedNav(
  sessions: readonly Session[],
  projects: readonly Project[],
  requests: readonly Request[],
) {
  const held = navCache.get(sessions);
  if (held && held.projects === projects && held.requests === requests) return held.value;
  const value = navigation(sessions, projects, requests);
  navCache.set(sessions, { projects, requests, value });
  return value;
}

export type SidebarSeenReader = {
  readonly version: number;
  readonly lastChange: SeenChange | undefined;
  isUnread(network: string, node: string, session: string): boolean;
  isFailedSeen(network: string, node: string, session: string, stoppedMs: number): boolean;
};

export type SidebarSeenOptions = {
  store: SidebarSeenReader;
  network: string;
  activeWindow?: boolean;
};

type Row = ReturnType<typeof navigation>["loose"][number] & {
  children?: Row[];
  description?: string;
  localStatus?: boolean;
};
type Location = {
  row: Row;
  session: Session;
  node: string;
  parent?: string;
  project?: string;
};
type Index = {
  nodes: SidebarNode[];
  here: string;
  rows: Map<string, Location>;
  waiting: Map<string, Set<string>>;
  store?: SidebarSeenReader;
  network: string;
  seenVersion: number;
};
type Tree = {
  projects: { id: string; path: string; active: number; conversations: Row[] }[];
  loose: Row[];
  targets: Map<string, { node: string; id: string }>;
  agents: Map<string, string>;
};

export async function startSidebarDraft(
  tree: Tree,
  project: string | null | undefined,
  onNode: (node: string, then: (wanted: () => boolean) => Promise<void>) => Promise<void>,
  start: (path?: string) => void,
) {
  if (project == null) return start();
  const target = tree.targets.get(project);
  if (!target) return;
  await onNode(target.node, async (wanted) => {
    if (wanted()) start(target.id);
  });
}

const indexes = new WeakMap<Tree, Index>();
const waitingFor = (node: SidebarNode) =>
  new Set(node.requests.filter((r) => !r.answer).map((r) => r.sessionId));

// Pure read-only derivation of unread and localStatus from per-machine seen state.
function applyReadState(
  row: Row,
  session: Session,
  nodeKey: string,
  viewing?: string,
  seen?: SidebarSeenOptions,
): void {
  if (!seen?.network) return;
  const isViewing = viewing === row.id;
  if (row.status === "error") {
    if (
      isViewing ||
      seen.store.isFailedSeen(seen.network, nodeKey, session.id, Number(session.stoppedMs))
    ) {
      row.localStatus = true;
    }
    return;
  }
  if (!row.status && !isViewing && seen.store.isUnread(seen.network, nodeKey, session.id)) {
    row.status = "unread";
  }
}

type SeenNetwork = {
  networkId: string;
  closed: boolean;
  node(key: string):
    | {
        closed: boolean;
        inRoster: boolean;
        sessions: { closed: boolean };
      }
    | undefined;
};

export function connectedSidebarNodes(
  network: SeenNetwork | undefined,
  id: string,
  nodes: readonly SidebarNode[],
) {
  if (!network || network.closed || network.networkId !== id) return [];
  return nodes.filter(({ key }) => {
    const node = network.node(key);
    return node?.inRoster && !node.closed && !node.sessions.closed;
  });
}

export function syncSidebarSeen(
  nodes: readonly SidebarNode[],
  here: string,
  selected: string | undefined,
  seen: { store: SidebarSeenStore; network: string; activeWindow?: boolean },
): void {
  seen.store.sync(nodes, here, selected, seen.network, seen.activeWindow ?? true);
}

function buildSidebar(
  nodes: SidebarNode[],
  here: string,
  previous?: Tree,
  selected?: string,
  seen?: SidebarSeenOptions,
) {
  const old = previous && indexes.get(previous);
  const network = seen?.network ?? "";
  const viewing = seen?.activeWindow === false || !selected ? undefined : selected;
  const targets = new Map<string, { node: string; id: string }>();
  const agents = new Map<string, string>();
  const rows = new Map<string, Location>();
  const allSessions = new Map<string, Session>();
  const resources = new Map(nodes.map((node) => [node.resource, node.key]));
  const idFor = (node: string, id: string) => (node === here ? id : `${node}:${id}`);
  const loose: Row[] = [];
  const projects = nodes.flatMap((node) => {
    const nav = cachedNav(node.sessions, node.projects, node.requests);
    const saved = new Set(node.projects.filter((p) => !p.hidden).map((p) => p.path));
    const byId = new Map<string, Session>();
    for (const session of node.sessions) {
      byId.set(session.id, session);
      allSessions.set(idFor(node.key, session.id), session);
    }
    const row = (entry: Row, project?: string): Row => {
      const id = idFor(node.key, entry.id);
      const result: Row = {
        ...entry,
        id,
        ...(node.key !== here ? { description: node.name } : {}),
      };
      targets.set(id, { node: node.key, id: entry.id });
      agents.set(id, entry.agent);
      const session = byId.get(entry.id)!;
      applyReadState(result, session, node.key, viewing, seen);
      rows.set(id, {
        row: result,
        node: node.key,
        project,
        session,
      });
      return result;
    };
    loose.push(...nav.loose.map((entry) => row(entry)));
    return nav.projects.map((project) => {
      const id = idFor(node.key, project.id);
      targets.set(id, { node: node.key, id: project.id });
      return {
        ...project,
        id,
        conversations: project.conversations.map((entry) => row(entry, id)),
        added: saved.has(project.path),
      };
    });
  });
  const parentOf = (session: Session) => {
    if (!session.parent) return undefined;
    try {
      const uri = parseUri(session.parent);
      const resource = Array.from(decodeId(uri.node), (byte) =>
        byte.toString(16).padStart(2, "0"),
      ).join("");
      const key = resources.get(resource);
      return uri.kind === "session" && uri.session && key ? idFor(key, uri.session) : undefined;
    } catch {
      return undefined;
    }
  };
  // Resolve the nearest visible ancestor across archived intermediates and break cycles
  // by keeping the first listed member of a cycle as a root.
  const nearest = new Map<string, string | undefined>();
  const visibleParent = new Map<string, string>();
  for (const start of rows.keys()) {
    if (nearest.has(start)) continue;
    const path = new Set<string>();
    let id: string | undefined = start;
    while (id && !nearest.has(id) && !path.has(id)) {
      path.add(id);
      const session = allSessions.get(id);
      id = session ? parentOf(session) : undefined;
    }
    let ancestor = id ? nearest.get(id) : undefined;
    let root: string | undefined;
    if (id && path.has(id)) {
      let inCycle = false;
      for (const member of path) {
        inCycle ||= member === id;
        if (inCycle && rows.has(member)) {
          root = ancestor = member;
          break;
        }
      }
    }
    for (const member of [...path].reverse()) {
      if (rows.has(member)) {
        if (ancestor && member !== root) visibleParent.set(member, ancestor);
        ancestor = member;
      }
      nearest.set(member, ancestor);
    }
  }
  const nest = (list: Row[]) =>
    list.filter((entry) => {
      const parent = visibleParent.get(entry.id);
      if (!parent || parent === entry.id || !rows.has(parent)) return true;
      rows.get(entry.id)!.parent = parent;
      const ancestor = rows.get(parent)!.row;
      ancestor.children ??= [];
      ancestor.children.push(entry);
      return false;
    });
  const compare = (a: Row, b: Row) => {
    const left = rows.get(a.id)!.session,
      right = rows.get(b.id)!.session;
    return (
      compareSessions(left, right) || compareId(targets.get(a.id)!.node, targets.get(b.id)!.node)
    );
  };
  loose.sort(compare);
  const nested = projects.flatMap(({ added, ...project }) => {
    const conversations = nest(project.conversations);
    return !added && !conversations.length ? [] : [{ ...project, conversations }];
  });
  const unplaced = nest(loose);
  for (const { row } of rows.values()) row.children?.sort(compare);
  const bases = new Map(
    nested.map((project) => [project.id, project.path.split(/[\\/]/).at(-1)?.toLowerCase() ?? ""]),
  );
  nested.sort(
    (a, b) =>
      compareId(bases.get(a.id)!, bases.get(b.id)!) ||
      compareId(a.path, b.path) ||
      compareId(targets.get(a.id)!.node, targets.get(b.id)!.node),
  );
  // Changes to membership or parent links need a fresh topology, but
  // identity is keyed by id even when a sibling was inserted ahead of it.
  const share = (list: Row[], prior?: Row[]): Row[] => {
    for (let i = 0; i < list.length; i++) {
      const row = list[i]!;
      const kept = old?.rows.get(row.id)?.row;
      if (row.children) row.children = share(row.children, kept?.children);
      if (kept && kept.children === row.children && sameRow(kept, row))
        rows.get(row.id)!.row = list[i] = kept;
    }
    return prior && prior.length === list.length && prior.every((r, i) => r === list[i])
      ? prior
      : list;
  };
  const priorProjects = new Map(previous?.projects.map((p) => [p.id, p]));
  const result = {
    projects: nested.map((p) => {
      const prior = priorProjects.get(p.id);
      p.conversations = share(p.conversations, prior?.conversations);
      return prior && prior.active === p.active && prior.conversations === p.conversations
        ? prior
        : p;
    }),
    loose: share(unplaced, previous?.loose),
    targets,
    agents,
  };
  indexes.set(result, {
    here,
    nodes: nodes.slice(),
    rows,
    waiting: new Map(nodes.map((n) => [n.key, waitingFor(n)])),
    store: seen?.store,
    network,
    seenVersion: seen?.store.version ?? 0,
  });
  return result;
}

function sameRow(a: Row, b: Row) {
  return (
    a.title === b.title &&
    a.agent === b.agent &&
    a.status === b.status &&
    a.localStatus === b.localStatus &&
    a.stoppedMs === b.stoppedMs &&
    a.description === b.description
  );
}

// Update only the changed row and the containers between it and the
// root. The index follows the latest immutable tree, never a stale fork.
export function sidebarNavigation(
  nodes: SidebarNode[],
  here: string,
  previous?: Tree,
  selected?: string,
  seen?: SidebarSeenOptions,
): Tree {
  const index = previous && indexes.get(previous);
  const network = seen?.network ?? "";
  const seenVersion = seen?.store.version ?? 0;
  const viewing = seen?.activeWindow === false || !selected ? undefined : selected;
  const rebuild = () => buildSidebar(nodes, here, previous, selected, seen);
  if (
    !previous ||
    !index ||
    index.here !== here ||
    index.nodes.length !== nodes.length ||
    index.store !== seen?.store ||
    index.network !== network
  )
    return rebuild();
  const changed = new Map<string, { session: Session; waiting: boolean }>();
  const waiting = new Map(index.waiting);
  if (seen && seenVersion !== index.seenVersion) {
    const delta = seen.store.lastChange;
    if (!delta || delta.version !== index.seenVersion + 1 || delta.network !== network) {
      return rebuild();
    }
    const idFor = (id: string) => (delta.node === here ? id : `${delta.node}:${id}`);
    const nodeWaiting = waiting.get(delta.node);
    if (!nodeWaiting) return rebuild();
    for (const rawId of delta.ids) {
      const id = idFor(rawId);
      const loc = index.rows.get(id);
      if (loc) changed.set(id, { session: loc.session, waiting: nodeWaiting.has(rawId) });
    }
  }
  for (let i = 0; i < nodes.length; i++) {
    const node = nodes[i]!,
      old = index.nodes[i]!;
    if (
      node.key !== old.key ||
      node.name !== old.name ||
      node.resource !== old.resource ||
      node.projects !== old.projects
    )
      return rebuild();
    const idFor = (id: string) => (node.key === here ? id : `${node.key}:${id}`);
    if (node.requests !== old.requests) {
      const before = index.waiting.get(node.key)!;
      const after = waitingFor(node);
      waiting.set(node.key, after);
      for (const id of new Set([...before, ...after])) {
        if (before.has(id) === after.has(id)) continue;
        const location = index.rows.get(idFor(id));
        if (
          !location ||
          node.projects.some(
            (p) => p.hidden && p.path === (location.session.checkout || location.session.cwd),
          )
        )
          return rebuild();
        changed.set(idFor(id), { session: location.session, waiting: after.has(id) });
      }
    }
    const edits = replacements(old.sessions, node.sessions);
    if (!edits) return rebuild();
    for (const { before: a, after: b } of edits) {
      if (
        a.id !== b.id ||
        a.unlisted !== b.unlisted ||
        a.parent !== b.parent ||
        a.cwd !== b.cwd ||
        a.checkout !== b.checkout ||
        a.scratch !== b.scratch ||
        a.home !== b.home ||
        a.createdMs !== b.createdMs ||
        node.projects.some((p) => p.hidden && p.path === (b.checkout || b.cwd))
      )
        return rebuild();
      if (!b.unlisted)
        changed.set(idFor(b.id), { session: b, waiting: waiting.get(node.key)!.has(b.id) });
    }
  }
  if (viewing && !changed.has(viewing)) {
    const current = index.rows.get(viewing);
    if (current) {
      const needsRowUpdate =
        current.row.status === "unread" ||
        (current.row.status === "error" && !current.row.localStatus);
      if (needsRowUpdate) {
        const target = previous.targets.get(viewing)!;
        changed.set(viewing, {
          session: current.session,
          waiting: waiting.get(target.node)!.has(target.id),
        });
      }
    }
  }
  let tree = previous;
  const locations = new Map<string, Location>();
  const get = (id: string) => locations.get(id) ?? index.rows.get(id);
  for (const [id, { session, waiting }] of changed) {
    const current = get(id);
    if (!current) return rebuild();
    const row: Row = {
      ...current.row,
      ...sessionRow(session, waiting),
      id,
      localStatus: undefined,
    };
    applyReadState(row, session, current.node, viewing, seen);
    let move = latest(session) !== latest(current.session);
    if (!move && sameRow(current.row, row)) {
      locations.set(id, { ...current, session });
      continue;
    }
    if (row.agent !== current.row.agent)
      tree = { ...tree, agents: new Map(tree.agents).set(id, row.agent) };
    let entry: Location = { ...current, row, session };
    const visited = new Set<string>();
    for (;;) {
      const key = entry.row.id;
      if (visited.has(key)) return rebuild();
      visited.add(key);
      locations.set(key, entry);
      const parent = entry.parent ? get(entry.parent) : undefined;
      const project = entry.project ? tree.projects.find((p) => p.id === entry.project) : undefined;
      const list = parent?.row.children ?? project?.conversations ?? tree.loose;
      const at = list.findIndex((r) => r.id === key);
      if (at < 0) return rebuild();
      const next = list.slice();
      next[at] = entry.row;
      if (move) {
        next.splice(at, 1);
        let lo = 0,
          hi = next.length;
        while (lo < hi) {
          const mid = (lo + hi) >>> 1;
          const other = next[mid]!;
          const order =
            compareSessions(get(other.id)!.session, entry.session) ||
            compareId(tree.targets.get(other.id)!.node, tree.targets.get(key)!.node);
          if (order < 0) lo = mid + 1;
          else hi = mid;
        }
        next.splice(lo, 0, entry.row);
        move = false;
      }
      if (parent) {
        entry = { ...parent, row: { ...parent.row, children: next } };
        continue;
      }
      if (project) {
        const projects = tree.projects.slice();
        projects[projects.indexOf(project)] = { ...project, conversations: next };
        tree = { ...tree, projects };
      } else tree = { ...tree, loose: next };
      break;
    }
  }
  indexes.delete(previous);
  for (const [id, entry] of locations) index.rows.set(id, entry);
  indexes.set(tree, { ...index, nodes: nodes.slice(), waiting, seenVersion });
  return tree;
}

const sidebarSessionSig = (s: Session) =>
  `${s.unlisted ? 1 : 0}\0${s.title}\0${s.agent}\0${s.state}\0${s.elsewhere?.busy ? 1 : 0}\0${s.lastTurn?.status ?? 0}\0${s.retry ? 1 : 0}\0${s.background.length}\0${s.watches.some((w) => w.attention)}\0${s.watches.some((w) => w.hold)}\0${s.stoppedMs}\0${s.createdMs}\0${s.scratch ? 1 : 0}\0${s.home ? 1 : 0}\0${s.cwd}\0${s.checkout}\0${s.parent}`;

// Signatures belong to a subscription. A returning Node can have the same
// key but different rows, including no rows until its first update.
export function watchSidebarNodes(net: NetworkStore, bump: () => void, rebound: () => void) {
  const unsubs: (() => void)[] = [];
  const stop = net.watchNodeOrder(() => {
    while (unsubs.length > 0) unsubs.pop()!();
    for (const key of net.nodeKeys) {
      const node = net.node(key);
      if (!node || node.closed) continue;
      const nodeSigs = new Map<string, string>();
      for (const [id, session] of node.sessions.entries) {
        nodeSigs.set(id, sidebarSessionSig(session));
      }
      const onSessionIds = (ids: readonly string[]) => {
        let relevant = false;
        for (const id of ids) {
          const session = node.sessions.get(id);
          if (!session) {
            if (nodeSigs.delete(id)) relevant = true;
            continue;
          }
          const nextSig = sidebarSessionSig(session);
          const path = session.checkout || session.cwd;
          const hiddenProj = path ? node.projects.get(path)?.hidden === true : false;
          if (nodeSigs.get(id) !== nextSig || hiddenProj) {
            nodeSigs.set(id, nextSig);
            relevant = true;
          }
        }
        if (relevant && node.sessions.synced) bump();
      };
      unsubs.push(
        node.sessions.watchChangedIds(onSessionIds),
        node.sessions.watchMeta(bump),
        node.projects.watchList(bump),
        node.requests.watchList(bump),
        node.connection.watchField("name", bump),
        node.connection.watchField("resourceId", bump),
      );
    }
    rebound();
  }, true);
  return () => {
    stop();
    while (unsubs.length > 0) unsubs.pop()!();
  };
}
