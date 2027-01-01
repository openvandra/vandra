import { create } from "@bufbuild/protobuf";
import {
  type PastSession,
  PastSessionSchema,
  type Project,
  type Session,
  usageId,
} from "@vandra/app";

export type ArchivedProjectGroup = {
  readonly path: string;
  readonly name: string;
  readonly latestMs: number;
  readonly removed: boolean;
  readonly entries: readonly PastSession[];
};

export type ArchivedSortOrder = "newest" | "oldest";

export type ArchivedProjectState = "listed" | "removed" | "unlisted" | "none";

export type ArchivedGroup = {
  readonly kind: "project" | "no-project";
  readonly key: string;
  readonly path: string;
  readonly name: string;
  readonly projectState: ArchivedProjectState;
  readonly latestMs: number;
  readonly removed: boolean;
  readonly entries: readonly PastSession[];
};

const NO_PROJECT_KEY = "__no_project__";

function latestMs(session: Session): bigint {
  let latest = session.createdMs;
  if (session.activeMs > latest) latest = session.activeMs;
  if (session.stoppedMs > latest) latest = session.stoppedMs;
  return latest;
}

function maxBigInt(a: bigint, b: bigint): bigint {
  if (a > b) return a;
  return b;
}

function mergeSessionIntoHistory(matched: PastSession, session: Session): PastSession {
  const home = matched.home || session.home || session.scratch || !session.cwd;
  const cwd = session.cwd || matched.cwd;
  const checkout = session.checkout || matched.checkout;
  const branch = session.branch || matched.branch;
  const removed = matched.removed || session.removed;
  const updatedMs = maxBigInt(latestMs(session), matched.updatedMs);
  if (
    matched.session === session.id &&
    matched.home === home &&
    matched.cwd === cwd &&
    matched.checkout === checkout &&
    matched.branch === branch &&
    matched.removed === removed &&
    matched.updatedMs === updatedMs
  ) {
    return matched;
  }
  return create(PastSessionSchema, {
    ...matched,
    session: session.id,
    cwd,
    checkout,
    branch,
    home,
    removed,
    updatedMs,
  });
}

function isProjectDirRemoved(items: readonly PastSession[]): boolean {
  const standalone = items.filter((entry) => !entry.checkout);
  return standalone.length > 0 && standalone.every((entry) => entry.removed);
}

function comparePast(a: PastSession, b: PastSession): number {
  if (a.updatedMs !== b.updatedMs) return b.updatedMs > a.updatedMs ? 1 : -1;
  if (a.id < b.id) return -1;
  if (a.id > b.id) return 1;
  return 0;
}

function unlistedIds(sessions: readonly Session[]): Set<string> {
  const ids = new Set<string>();
  for (const session of sessions) {
    if (session.unlisted && !session.nativeTerminal) ids.add(session.id);
  }
  return ids;
}

function folderName(path: string): string {
  return path.split(/[\\/]/).filter(Boolean).at(-1) || path;
}

/**
 * Merges agent-reported history with archived Vandra sessions that are absent
 * from history (for example ACP agents without ListSessions, entries beyond
 * the agent history cap, or freshly archived conversations before refresh).
 *
 * Synthetic entries preserve `usageId` as their lookup id when a native id is
 * known so cost lookup keeps working, while leaving `native` empty so fork
 * remains gated on a real native history entry.
 */
export function withArchived(
  past: readonly PastSession[],
  sessions: readonly Session[],
): PastSession[] {
  const unlisted = unlistedIds(sessions);
  const result = past.slice();
  const linkedSessionIndex = new Map<string, number>();
  const unlinkedNativeIndex = new Map<string, number>();
  const seenIds = new Set<string>();

  for (let i = 0; i < result.length; i++) {
    const entry = result[i]!;
    // Only entries that remain visible in archive/history views may stand for
    // an archived session or reserve an id; `gone` entries or ones tied to a
    // still-listed wrapper are filtered out later and must never suppress
    // synthesis or force a synthetic entry off its native usageId.
    const visible = !entry.gone && (!entry.session || unlisted.has(entry.session));
    if (!visible) continue;
    seenIds.add(entry.id);
    if (entry.session) {
      if (!linkedSessionIndex.has(entry.session)) linkedSessionIndex.set(entry.session, i);
    } else if (entry.native) {
      const key = `${entry.agent}:${entry.native}`;
      if (!unlinkedNativeIndex.has(key)) unlinkedNativeIndex.set(key, i);
    }
  }

  const synthetic: PastSession[] = [];
  const handled = new Set<string>();
  for (const session of sessions) {
    if (!session.unlisted || session.nativeTerminal || handled.has(session.id)) {
      continue;
    }
    const linkedIndex = linkedSessionIndex.get(session.id);
    if (linkedIndex !== undefined) {
      // Carry the archived session's classification (such as scratch/home or
      // checkout) onto the linked history entry so grouping stays accurate.
      handled.add(session.id);
      result[linkedIndex] = mergeSessionIntoHistory(result[linkedIndex]!, session);
      continue;
    }
    const nativePair = session.native ? `${session.agent}:${session.native}` : "";
    const matchIndex = nativePair ? unlinkedNativeIndex.get(nativePair) : undefined;
    if (matchIndex !== undefined) {
      // Attach this archived session ID so Unarchive and direct open work, and
      // consume the slot so any additional archived wrapper around the same
      // native id still gets its own synthetic row.
      unlinkedNativeIndex.delete(nativePair);
      handled.add(session.id);
      result[matchIndex] = mergeSessionIntoHistory(result[matchIndex]!, session);
      continue;
    }
    const nativeKey = session.native ? usageId(session.agent, session.native) : "";
    const id = nativeKey && !seenIds.has(nativeKey) ? nativeKey : `session:${session.id}`;
    seenIds.add(id);
    handled.add(session.id);
    synthetic.push(
      create(PastSessionSchema, {
        id,
        agent: session.agent,
        cwd: session.cwd,
        title: session.title,
        updatedMs: latestMs(session),
        session: session.id,
        checkout: session.checkout,
        branch: session.branch,
        home: session.home || session.scratch || !session.cwd,
        removed: session.removed,
        ...(session.elsewhere ? { elsewhere: session.elsewhere } : {}),
      }),
    );
  }
  return synthetic.length > 0 ? [...result, ...synthetic] : result;
}

/**
 * Returns visible archived and historical conversations belonging to `path`,
 * sorted newest first.
 */
export function pastInProject(
  past: readonly PastSession[],
  sessions: readonly Session[],
  path: string,
): PastSession[] {
  const unlisted = unlistedIds(sessions);
  return withArchived(past, sessions)
    .filter(
      (entry) =>
        !entry.gone &&
        !entry.home &&
        (entry.checkout || entry.cwd) === path &&
        (!entry.session || unlisted.has(entry.session)),
    )
    .sort(comparePast);
}

/**
 * Returns visible archived and historical conversations that do not belong to
 * any project (scratch, home directory, or empty cwd), sorted newest first.
 */
export function archivedAtHome(
  past: readonly PastSession[],
  sessions: readonly Session[],
): PastSession[] {
  const unlisted = unlistedIds(sessions);
  return withArchived(past, sessions)
    .filter((entry) => !entry.gone && entry.home && (!entry.session || unlisted.has(entry.session)))
    .sort(comparePast);
}

/**
 * Groups archived Vandra sessions whose project is no longer listed on Home
 * (removed from Vandra via `hidden`, never added as a project, or deleted on
 * disk), sorted by most recent activity per project. Merges available `past`
 * history so entries backed by native history keep Fork support.
 */
export function archivedInRemovedProjects(
  past: readonly PastSession[],
  sessions: readonly Session[],
  projects: readonly Project[],
): ArchivedProjectGroup[] {
  const listedPaths = new Set<string>();
  for (const project of projects) {
    if (!project.hidden) listedPaths.add(project.path);
  }
  const unlisted = unlistedIds(sessions);

  const entries = withArchived(past, sessions)
    .filter((entry) => {
      if (entry.gone || entry.home || !entry.session || !unlisted.has(entry.session)) return false;
      const path = entry.checkout || entry.cwd;
      return Boolean(path) && !listedPaths.has(path);
    })
    .sort(comparePast);
  if (entries.length === 0) return [];

  const byPath = new Map<string, PastSession[]>();
  for (const entry of entries) {
    const path = entry.checkout || entry.cwd;
    if (!path) continue;
    const bucket = byPath.get(path);
    if (bucket) bucket.push(entry);
    else byPath.set(path, [entry]);
  }

  const groups: ArchivedProjectGroup[] = [];
  for (const [path, items] of byPath) {
    const latest = items.reduce((max, entry) => Math.max(max, Number(entry.updatedMs)), 0);
    groups.push({
      path,
      name: folderName(path),
      latestMs: latest,
      removed: isProjectDirRemoved(items),
      entries: items,
    });
  }
  groups.sort((a, b) => {
    if (a.latestMs !== b.latestMs) return b.latestMs - a.latestMs;
    if (a.path < b.path) return -1;
    if (a.path > b.path) return 1;
    return 0;
  });
  return groups;
}

export function filterPast(
  entries: readonly PastSession[],
  query: string,
  untitled: string,
): PastSession[] {
  const text = query.trim().toLocaleLowerCase();
  if (!text) return [...entries];
  return entries.filter((entry) => {
    const title = (entry.title || untitled).toLocaleLowerCase();
    const branch = entry.branch.toLocaleLowerCase();
    return title.includes(text) || branch.includes(text);
  });
}

export function filterArchivedProjectGroups(
  groups: readonly ArchivedProjectGroup[],
  query: string,
  untitled: string,
): ArchivedProjectGroup[] {
  const text = query.trim().toLocaleLowerCase();
  if (!text) return [...groups];
  const out: ArchivedProjectGroup[] = [];
  for (const group of groups) {
    const matchesProject = `${group.name}\n${group.path}`.toLocaleLowerCase().includes(text);
    if (matchesProject) {
      out.push(group);
      continue;
    }
    const entries = filterPast(group.entries, text, untitled);
    if (entries.length > 0) out.push({ ...group, entries });
  }
  return out;
}

function comparePastOrder(sort: ArchivedSortOrder) {
  return (a: PastSession, b: PastSession): number => {
    if (a.updatedMs !== b.updatedMs) {
      const diff = b.updatedMs > a.updatedMs ? 1 : -1;
      return sort === "oldest" ? -diff : diff;
    }
    if (a.id < b.id) return -1;
    if (a.id > b.id) return 1;
    return 0;
  };
}

/**
 * Builds the complete project-grouped archive view for the centralized Archive
 * page, covering active projects, removed/unlisted projects, and conversations
 * without a project.
 */
export function allArchivedGroups(
  past: readonly PastSession[],
  sessions: readonly Session[],
  projects: readonly Project[],
  options: { readonly noProjectLabel: string; readonly sort?: ArchivedSortOrder },
): ArchivedGroup[] {
  const sort = options.sort ?? "newest";
  const unlisted = unlistedIds(sessions);
  const projectByPath = new Map<string, Project>();
  for (const project of projects) projectByPath.set(project.path, project);

  const visible = withArchived(past, sessions).filter(
    (entry) => !entry.gone && Boolean(entry.session) && unlisted.has(entry.session),
  );
  if (visible.length === 0) return [];

  const buckets = new Map<
    string,
    { kind: "project" | "no-project"; path: string; entries: PastSession[] }
  >();
  for (const entry of visible) {
    const isNoProject = entry.home || !entry.cwd;
    const path = isNoProject ? "" : entry.checkout || entry.cwd;
    const key = isNoProject ? NO_PROJECT_KEY : path;
    const held = buckets.get(key);
    if (held) held.entries.push(entry);
    else buckets.set(key, { kind: isNoProject ? "no-project" : "project", path, entries: [entry] });
  }

  const orderEntries = comparePastOrder(sort);
  const groups: ArchivedGroup[] = [];
  for (const [key, bucket] of buckets) {
    bucket.entries.sort(orderEntries);
    const removed = bucket.kind === "project" && isProjectDirRemoved(bucket.entries);
    let projectState: ArchivedProjectState = "none";
    if (bucket.kind === "project") {
      const record = projectByPath.get(bucket.path);
      if (record && !record.hidden && !removed) projectState = "listed";
      else if (record?.hidden || removed) projectState = "removed";
      else projectState = "unlisted";
    }
    const leadMs = Number(bucket.entries[0]?.updatedMs ?? 0n);
    groups.push({
      kind: bucket.kind,
      key,
      path: bucket.path,
      name: bucket.kind === "no-project" ? options.noProjectLabel : folderName(bucket.path),
      projectState,
      latestMs: leadMs,
      removed,
      entries: bucket.entries,
    });
  }

  groups.sort((a, b) => {
    if (a.latestMs !== b.latestMs) {
      return sort === "oldest" ? a.latestMs - b.latestMs : b.latestMs - a.latestMs;
    }
    if (a.key < b.key) return -1;
    if (a.key > b.key) return 1;
    return 0;
  });
  return groups;
}

export function filterArchivedGroups(
  groups: readonly ArchivedGroup[],
  query: string,
  untitled: string,
): ArchivedGroup[] {
  const text = query.trim().toLocaleLowerCase();
  if (!text) return [...groups];
  const out: ArchivedGroup[] = [];
  for (const group of groups) {
    const matchesGroup = `${group.name}\n${group.path}`.toLocaleLowerCase().includes(text);
    if (matchesGroup) {
      out.push(group);
      continue;
    }
    const entries = filterPast(group.entries, text, untitled);
    if (entries.length > 0) out.push({ ...group, entries });
  }
  return out;
}

/**
 * Returns a stable key representing only the session state that can affect
 * archived/history projections (`unlisted` sessions' display/grouping fields
 * and whether any `past`-linked session is currently unlisted). Active-turn
 * streaming updates on unrelated listed sessions produce the same key.
 */
export function archiveProjectionKey(
  past: readonly PastSession[],
  sessions: readonly Session[],
): string {
  const historySessionIds = new Set<string>();
  for (const entry of past) {
    if (entry.session) historySessionIds.add(entry.session);
  }
  const parts: string[] = [];
  for (const s of sessions) {
    if (!s.unlisted) {
      if (historySessionIds.has(s.id)) parts.push(`L:${s.id}`);
      continue;
    }
    if (s.nativeTerminal) continue;
    parts.push(
      `U:${s.id}\0${s.agent}\0${s.native}\0${s.title}\0${s.cwd}\0${s.checkout}\0${s.branch}\0${s.home ? 1 : 0}${s.scratch ? 1 : 0}${s.removed ? 1 : 0}\0${latestMs(s)}`,
    );
  }
  return parts.join("\n");
}

/**
 * Returns the project path that should be added when unarchiving `entry`
 * from a removed (`hidden: true`) or unlisted project, so the restored
 * conversation appears in Home and the sidebar.
 */
export function needsProjectRestore(
  entry: PastSession,
  projects: readonly Project[],
): string | undefined {
  // A deleted worktree (`removed: true` with `checkout` set) may still have an
  // existing parent repo at `checkout`; only skip when the project's own
  // directory is removed.
  if (entry.home || (entry.removed && !entry.checkout)) return undefined;
  const path = entry.checkout || entry.cwd;
  if (!path) return undefined;
  const record = projects.find((project) => project.path === path);
  return !record || record.hidden ? path : undefined;
}
