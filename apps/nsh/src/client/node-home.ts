import { type Project, type Session, type SessionUsage, usageId } from "@vandra/app";
import type { ConversationStatusMarkStatus as ConversationStatus } from "agentui/native";
import { type ConversationRow, costLabel } from "../views/conversationRows.ts";
import { conversationStatus } from "../views/conversationStatus.ts";
import type { HomeProject } from "../views/homeProjects.ts";
import type { CollectionStore } from "./collection-store.ts";
import type { NodeStore } from "./node-store.ts";

export type LooseGroupKey = "today" | "yesterday" | "earlier";
export type HomeGroupIds = {
  readonly key: LooseGroupKey;
  readonly ids: readonly string[];
};

const PRESSING_ORDER: readonly ConversationStatus[] = ["waiting", "error", "running"];

function usageFacts(entry: SessionUsage | undefined): {
  cost?: number;
  unpriced: boolean;
  updatedMs: number;
} {
  if (!entry) return { cost: undefined, unpriced: false, updatedMs: 0 };
  const priced = entry.models.every((model) => Number.isFinite(model.cost) && model.cost >= 0);
  return {
    cost: priced ? entry.models.reduce((sum, model) => sum + model.cost, 0) : undefined,
    unpriced: entry.models.some((model) => model.unpriced > 0n),
    updatedMs: Number(entry.updatedMs ?? 0n),
  };
}

function sameFacts(a?: ConversationRow, b?: ConversationRow) {
  return (
    a?.active === b?.active &&
    a?.status === b?.status &&
    a?.cost === b?.cost &&
    a?.unpriced === b?.unpriced
  );
}

function sameConversationRow(a: ConversationRow | undefined, b: ConversationRow): boolean {
  if (!a) return false;
  return (
    a.session.id === b.session.id &&
    a.session.title === b.session.title &&
    a.session.agent === b.session.agent &&
    a.session.branch === b.session.branch &&
    a.session.cwd === b.session.cwd &&
    a.session.checkout === b.session.checkout &&
    a.session.scratch === b.session.scratch &&
    a.session.home === b.session.home &&
    a.status === b.status &&
    a.active === b.active &&
    a.cost === b.cost &&
    a.unpriced === b.unpriced
  );
}

function sameHomeProject(a: HomeProject | undefined, b: HomeProject): boolean {
  if (!a) return false;
  return (
    a.path === b.path &&
    a.name === b.name &&
    a.active === b.active &&
    a.cost === b.cost &&
    a.status === b.status
  );
}

function compareDesc(aKey: number, aId: string, bKey: number, bId: string): number {
  if (aKey !== bKey) return bKey - aKey;
  if (aId < bId) return -1;
  if (aId > bId) return 1;
  return 0;
}

class SortedIds {
  #ids: string[] = [];
  #reorder = false;
  batch = false;
  get ids() {
    if (this.#reorder) {
      this.#ids = [...this.#keys.keys()].sort((a, b) =>
        compareDesc(this.#keys.get(a)!, a, this.#keys.get(b)!, b),
      );
      this.#reorder = false;
    }
    return this.#ids;
  }
  #keys = new Map<string, number>();

  has(id: string): boolean {
    return this.#keys.has(id);
  }

  /** Returns true only if membership or sorted position actually changed. */
  upsert(id: string, key: number): boolean {
    const prevKey = this.#keys.get(id);
    if (this.batch && prevKey !== key) {
      this.#keys.set(id, key);
      this.#reorder = true;
      return true;
    }
    if (prevKey === undefined) {
      this.#keys.set(id, key);
      const next = this.ids.slice();
      next.splice(this.#insertPos(next, key, id), 0, id);
      this.#ids = next;
      return true;
    }
    if (prevKey === key) return false;
    const idx = this.ids.indexOf(id);
    this.#keys.set(id, key);
    const afterPrev =
      idx <= 0 ||
      compareDesc(this.#keys.get(this.ids[idx - 1]!)!, this.ids[idx - 1]!, key, id) <= 0;
    const beforeNext =
      idx < 0 ||
      idx >= this.ids.length - 1 ||
      compareDesc(key, id, this.#keys.get(this.ids[idx + 1]!)!, this.ids[idx + 1]!) <= 0;
    if (idx >= 0 && afterPrev && beforeNext) return false;
    const next = this.ids.slice();
    if (idx >= 0) next.splice(idx, 1);
    next.splice(this.#insertPos(next, key, id), 0, id);
    this.#ids = next;
    return true;
  }

  remove(id: string): boolean {
    if (!this.#keys.delete(id)) return false;
    if (this.batch) {
      this.#reorder = true;
      return true;
    }
    const idx = this.ids.indexOf(id);
    if (idx < 0) return false;
    const next = this.ids.slice();
    next.splice(idx, 1);
    this.#ids = next;
    return true;
  }

  #insertPos(ids: readonly string[], key: number, id: string): number {
    let lo = 0;
    let hi = ids.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      const midId = ids[mid]!;
      if (compareDesc(this.#keys.get(midId)!, midId, key, id) < 0) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }

  clear(): void {
    this.#ids = [];
    this.#keys.clear();
  }
}

type GroupBucket = "now" | LooseGroupKey | "none";

/**
 * Per-node incrementally maintained HomePage projection.
 *
 * Updates in O(delta) on single session/request/usage/project changes so
 * switching Nodes reuses the already-computed lists with zero full-table scans
 * and unrelated updates emit zero notifications or row redraws.
 */
export class NodeHomeIndex {
  readonly #node: NodeStore;
  readonly #todayMs: number;
  readonly #yesterdayMs: number;

  #rows = new Map<string, ConversationRow>();
  #rowBuckets = new Map<string, GroupBucket>();
  #sessionUsageKey = new Map<string, string>();
  #usageKeyToSessions = new Map<string, Set<string>>();
  #sessionProjectPath = new Map<string, string>();
  #projectSessions = new Map<string, Set<string>>();
  #totals = new Map<
    string,
    {
      cost: number;
      priced: number;
      unpriced: number;
      active: number;
      latest: number;
      waiting: number;
      running: number;
      error: number;
    }
  >();
  #titleListeners = new Set<(before: string, after: string) => void>();

  #pressing = new SortedIds();
  #today = new SortedIds();
  #yesterday = new SortedIds();
  #earlier = new SortedIds();
  #looseGroups: HomeGroupIds[] = [];

  #projects = new Map<string, HomeProject>();
  #projectOrder = new SortedIds();

  #rowListeners = new Map<string, Set<(row: ConversationRow | undefined) => void>>();
  #projectListeners = new Map<string, Set<(project: HomeProject | undefined) => void>>();
  #pressingListeners = new Set<(ids: readonly string[]) => void>();
  #looseListeners = new Set<(groups: readonly HomeGroupIds[]) => void>();
  #projectOrderListeners = new Set<(paths: readonly string[]) => void>();

  #unsubs: (() => void)[] = [];
  #usageStore?: CollectionStore<SessionUsage>;
  #usageUnsub?: () => void;
  #closed = false;

  // Instrumentation for PRINCIPLE.md counting tests.
  recomputeSessionCount = 0;
  recomputeProjectCount = 0;
  groupNotifyCount = 0;
  projectOrderNotifyCount = 0;

  constructor(node: NodeStore, now = Date.now()) {
    this.#node = node;
    const day = new Date(now);
    day.setHours(0, 0, 0, 0);
    this.#todayMs = day.getTime();
    day.setDate(day.getDate() - 1);
    this.#yesterdayMs = day.getTime();

    this.#bindUsageStore();

    this.#batch(true);
    // Initial seed from currently resident rows.
    for (const session of node.sessions.entries.values()) {
      this.#recomputeSession(session.id, false);
    }
    for (const project of node.projects.entries.values()) {
      this.#recomputeProject(project.path, false);
    }
    this.#batch(false);
    this.#rebuildLooseGroups();

    this.#unsubs.push(
      node.sessions.watchChangedIds((ids) => this.#onSessionsChanged(ids)),
      node.projects.watchChangedIds((ids) => this.#onProjectsChanged(ids)),
      node.watchWaitingChanges((ids) => this.#onWaitingChanged(ids)),
    );
  }

  /** Re-binds usage listener if activeCollections were opened/reopened. */
  ensureUsageBound(): void {
    if (this.#closed) return;
    const store = this.#node.activeCollections?.usage;
    if (store === this.#usageStore) return;
    this.#bindUsageStore();
    if (store && store.size > 0) {
      this.#onUsageChanged([...store.entries.keys()]);
    }
  }

  #bindUsageStore(): void {
    this.#usageUnsub?.();
    this.#usageUnsub = undefined;
    const store = this.#node.activeCollections?.usage;
    this.#usageStore = store;
    if (!store) return;
    this.#usageUnsub = store.watchChangedIds((ids) => this.#onUsageChanged(ids));
  }

  get pressingIds(): readonly string[] {
    return this.#pressing.ids;
  }

  get looseGroups(): readonly HomeGroupIds[] {
    return this.#looseGroups;
  }

  get projectIds(): readonly string[] {
    return this.#projectOrder.ids;
  }

  row(id: string): ConversationRow | undefined {
    return this.#rows.get(id);
  }

  project(path: string): HomeProject | undefined {
    return this.#projects.get(path);
  }

  watchRow(
    id: string,
    fn: (row: ConversationRow | undefined) => void,
    emitInitial = false,
  ): () => void {
    let set = this.#rowListeners.get(id);
    if (!set) {
      set = new Set();
      this.#rowListeners.set(id, set);
    }
    set.add(fn);
    if (emitInitial) fn(this.#rows.get(id));
    return () => {
      set.delete(fn);
      if (set.size === 0) this.#rowListeners.delete(id);
    };
  }

  watchProject(
    path: string,
    fn: (project: HomeProject | undefined) => void,
    emitInitial = false,
  ): () => void {
    let set = this.#projectListeners.get(path);
    if (!set) {
      set = new Set();
      this.#projectListeners.set(path, set);
    }
    set.add(fn);
    if (emitInitial) fn(this.#projects.get(path));
    return () => {
      set.delete(fn);
      if (set.size === 0) this.#projectListeners.delete(path);
    };
  }

  watchPressing(fn: (ids: readonly string[]) => void, emitInitial = false): () => void {
    this.#pressingListeners.add(fn);
    if (emitInitial) fn(this.#pressing.ids);
    return () => {
      this.#pressingListeners.delete(fn);
    };
  }

  watchLoose(fn: (groups: readonly HomeGroupIds[]) => void, emitInitial = false): () => void {
    this.#looseListeners.add(fn);
    if (emitInitial) fn(this.#looseGroups);
    return () => {
      this.#looseListeners.delete(fn);
    };
  }

  watchProjectOrder(fn: (paths: readonly string[]) => void, emitInitial = false): () => void {
    this.#projectOrderListeners.add(fn);
    if (emitInitial) fn(this.#projectOrder.ids);
    return () => {
      this.#projectOrderListeners.delete(fn);
    };
  }

  watchMatches(query: string, changed: () => void) {
    const text = query.trim().toLowerCase();
    const matches = (title: string) => (title || "Untitled").toLowerCase().includes(text);
    const update = (before: string, after: string) => {
      if (matches(before) !== matches(after)) changed();
    };
    this.#titleListeners.add(update);
    return () => {
      this.#titleListeners.delete(update);
    };
  }

  #batch(active: boolean) {
    for (const order of [
      this.#pressing,
      this.#today,
      this.#yesterday,
      this.#earlier,
      this.#projectOrder,
    ])
      order.batch = active;
  }

  /** Filtered views used only when a non-empty search query is typed. */
  filteredPressing(query: string): readonly string[] {
    const text = query.trim().toLowerCase();
    if (!text) return this.#pressing.ids;
    return this.#pressing.ids.filter((id) => {
      const row = this.#rows.get(id);
      return row ? (row.session.title || "Untitled").toLowerCase().includes(text) : false;
    });
  }

  filteredLoose(query: string): readonly HomeGroupIds[] {
    const text = query.trim().toLowerCase();
    if (!text) return this.#looseGroups;
    const out: HomeGroupIds[] = [];
    for (const group of this.#looseGroups) {
      const ids = group.ids.filter((id) => {
        const row = this.#rows.get(id);
        return row ? (row.session.title || "Untitled").toLowerCase().includes(text) : false;
      });
      if (ids.length > 0) out.push({ key: group.key, ids });
    }
    return out;
  }

  filteredProjects(query: string): readonly string[] {
    const text = query.trim().toLowerCase();
    if (!text) return this.#projectOrder.ids;
    return this.#projectOrder.ids.filter((path) => {
      const project = this.#projects.get(path);
      return project ? `${project.name}\n${project.path}`.toLowerCase().includes(text) : false;
    });
  }

  #bucketOf(session: Session, status: ConversationStatus | undefined, active: number): GroupBucket {
    if (session.unlisted) return "none";
    if (status) return "now";
    if (!session.scratch && !session.home) return "none";
    if (active >= this.#todayMs) return "today";
    if (active >= this.#yesterdayMs) return "yesterday";
    return "earlier";
  }

  #sortedFor(bucket: GroupBucket): SortedIds | undefined {
    if (bucket === "now") return this.#pressing;
    if (bucket === "today") return this.#today;
    if (bucket === "yesterday") return this.#yesterday;
    if (bucket === "earlier") return this.#earlier;
    return undefined;
  }

  #onSessionsChanged(ids: readonly string[]): void {
    if (this.#closed) return;
    let pressingChanged = false;
    let looseChanged = false;
    const touchedProjects = new Set<string>();

    this.#batch(ids.length > 32);
    for (const id of ids) {
      const prevRow = this.#rows.get(id);
      const prevPath = this.#sessionProjectPath.get(id);
      const delta = this.#recomputeSession(id, true);
      if (delta.pressingChanged) pressingChanged = true;
      if (delta.looseChanged) looseChanged = true;
      const nextPath = this.#sessionProjectPath.get(id);
      const nextRow = this.#rows.get(id);
      if (prevPath !== nextPath || !sameFacts(prevRow, nextRow)) {
        if (prevPath) touchedProjects.add(prevPath);
        if (nextPath) touchedProjects.add(nextPath);
      }
    }

    this.#batch(false);
    this.#flushProjectDeltas(touchedProjects);
    this.#flushGroupDeltas(pressingChanged, looseChanged);
  }

  #onProjectsChanged(paths: readonly string[]): void {
    if (this.#closed) return;
    this.#flushProjectDeltas(paths);
  }

  #onUsageChanged(usageKeys: readonly string[]): void {
    if (this.#closed) return;
    let pressingChanged = false;
    let looseChanged = false;
    const touchedProjects = new Set<string>();

    for (const key of usageKeys) {
      const sessionIds = this.#usageKeyToSessions.get(key);
      if (!sessionIds) continue;
      for (const sessionId of sessionIds) {
        const delta = this.#recomputeSession(sessionId, true);
        if (delta.pressingChanged) pressingChanged = true;
        if (delta.looseChanged) looseChanged = true;
        const path = this.#sessionProjectPath.get(sessionId);
        if (path) touchedProjects.add(path);
      }
    }

    this.#flushProjectDeltas(touchedProjects);
    this.#flushGroupDeltas(pressingChanged, looseChanged);
  }

  #onWaitingChanged(ids: readonly string[]): void {
    if (this.#closed || ids.length === 0) return;
    let pressingChanged = false;
    let looseChanged = false;
    const touchedProjects = new Set<string>();

    for (const id of ids) {
      if (!this.#rows.has(id)) continue;
      const delta = this.#recomputeSession(id, true);
      if (delta.pressingChanged) pressingChanged = true;
      if (delta.looseChanged) looseChanged = true;
      const path = this.#sessionProjectPath.get(id);
      if (path) touchedProjects.add(path);
    }

    this.#flushProjectDeltas(touchedProjects);
    this.#flushGroupDeltas(pressingChanged, looseChanged);
  }

  #recomputeSession(
    id: string,
    emitRow: boolean,
  ): { pressingChanged: boolean; looseChanged: boolean } {
    this.recomputeSessionCount++;
    const session = this.#node.sessions.get(id);
    const prevBucket = this.#rowBuckets.get(id) ?? "none";

    const previousPath = this.#sessionProjectPath.get(id);
    const previousRow = this.#rows.get(id);
    if (!session) {
      if (previousPath && previousRow) this.#count(previousPath, previousRow, -1);
      const had = this.#rows.delete(id);
      this.#rowBuckets.delete(id);
      this.#unlinkSessionUsage(id);
      this.#unlinkSessionProject(id);
      const prevSorted = this.#sortedFor(prevBucket);
      const removed = prevSorted ? prevSorted.remove(id) : false;
      if (emitRow && had) this.#emitRow(id, undefined);
      return {
        pressingChanged: prevBucket === "now" && removed,
        looseChanged: prevBucket !== "now" && prevBucket !== "none" && removed,
      };
    }

    // Maintain usage reverse map.
    const uKey = session.native ? usageId(session.agent, session.native) : "";
    this.#linkSessionUsage(id, uKey);

    // Maintain project membership map.
    const projPath = session.scratch || session.home ? "" : session.checkout || session.cwd;

    const used = uKey ? this.#node.activeCollections?.usage.get(uKey) : undefined;
    const facts = usageFacts(used);
    const waitingSet = this.#node.hasWaitingRequest(id) ? new Set([id]) : new Set<string>();
    const status = conversationStatus(session, waitingSet);
    const active = Math.max(Number(session.createdMs), facts.updatedMs);

    const nextRow: ConversationRow = {
      session,
      status,
      active,
      cost: facts.cost,
      unpriced: facts.unpriced,
    };

    const prevRow = this.#rows.get(id);
    const rowChanged = !sameConversationRow(prevRow, nextRow);
    if (previousPath !== projPath || !sameFacts(previousRow, nextRow)) {
      if (previousPath && previousRow) this.#count(previousPath, previousRow, -1);
      if (projPath) this.#count(projPath, nextRow, 1);
    }
    this.#linkSessionProject(id, projPath);
    this.#rows.set(id, nextRow);

    const nextBucket = this.#bucketOf(session, status, active);
    let pressingChanged = false;
    let looseChanged = false;

    if (prevBucket !== nextBucket) {
      const oldSorted = this.#sortedFor(prevBucket);
      if (oldSorted?.remove(id)) {
        if (prevBucket === "now") pressingChanged = true;
        else if (prevBucket !== "none") looseChanged = true;
      }
      this.#rowBuckets.set(id, nextBucket);
      const newSorted = this.#sortedFor(nextBucket);
      if (newSorted?.upsert(id, active)) {
        if (nextBucket === "now") pressingChanged = true;
        else if (nextBucket !== "none") looseChanged = true;
      }
    } else if (nextBucket !== "none") {
      const sorted = this.#sortedFor(nextBucket)!;
      if (sorted.upsert(id, active)) {
        if (nextBucket === "now") pressingChanged = true;
        else looseChanged = true;
      }
    }

    if (emitRow && rowChanged) {
      this.#emitRow(id, nextRow);
    }

    if (
      emitRow &&
      prevRow &&
      prevRow.session.title !== session.title &&
      prevBucket === nextBucket &&
      nextBucket !== "none"
    )
      for (const listener of this.#titleListeners) listener(prevRow.session.title, session.title);
    return { pressingChanged, looseChanged };
  }

  #count(path: string, row: ConversationRow, delta: number) {
    const totals = this.#totals.get(path) ?? {
      cost: 0,
      priced: 0,
      unpriced: 0,
      active: 0,
      latest: 0,
      waiting: 0,
      running: 0,
      error: 0,
    };
    if (row.cost !== undefined) {
      totals.priced += delta;
      totals.cost = totals.priced ? totals.cost + delta * row.cost : 0;
    }
    if (row.unpriced) totals.unpriced += delta;
    if (row.status === "waiting" || row.status === "running" || row.status === "error")
      totals[row.status] += delta;
    if (row.active > totals.active && delta > 0) {
      totals.active = row.active;
      totals.latest = 1;
    } else if (row.active === totals.active) totals.latest += delta;
    this.#totals.set(path, totals);
  }

  #recomputeProject(path: string, emitRow: boolean): boolean {
    const project: Project | undefined = this.#node.projects.get(path);
    if (!project || project.hidden) {
      const had = this.#projects.delete(path);
      const orderChanged = this.#projectOrder.remove(path);
      if (emitRow && had) this.#emitProject(path, undefined);
      return orderChanged;
    }

    this.recomputeProjectCount++;
    const sessionIds = this.#projectSessions.get(path);
    const totals = this.#totals.get(path);
    // Only removing the last maximum needs a scan of this project.
    if (totals && !totals.latest && sessionIds) {
      totals.active = 0;
      for (const id of sessionIds) {
        const at = this.#rows.get(id)!.active;
        if (at > totals.active) {
          totals.active = at;
          totals.latest = 1;
        } else if (at === totals.active) totals.latest++;
      }
    }
    const active = Math.max(Number(project.addedMs), totals?.active ?? 0);
    const status = totals?.waiting
      ? PRESSING_ORDER[0]
      : totals?.error
        ? PRESSING_ORDER[1]
        : totals?.running
          ? PRESSING_ORDER[2]
          : undefined;
    const next: HomeProject = {
      path: project.path,
      name: project.path.split(/[\\/]/).filter(Boolean).at(-1) || project.path,
      active,
      cost: totals?.priced
        ? (costLabel({ cost: Math.max(0, totals.cost), unpriced: totals.unpriced > 0 }) ?? "")
        : "",
      status,
    };

    const prev = this.#projects.get(path);
    const changed = !sameHomeProject(prev, next);
    this.#projects.set(path, next);
    const orderChanged = this.#projectOrder.upsert(path, active);

    if (emitRow && changed) {
      this.#emitProject(path, next);
    }
    return orderChanged;
  }

  #flushProjectDeltas(paths: Iterable<string>): void {
    let orderChanged = false;
    for (const path of paths) {
      if (this.#recomputeProject(path, true)) orderChanged = true;
    }
    if (orderChanged) {
      this.projectOrderNotifyCount++;
      const snapshot = this.#projectOrder.ids;
      for (const fn of [...this.#projectOrderListeners]) fn(snapshot);
    }
  }

  #flushGroupDeltas(pressingChanged: boolean, looseChanged: boolean): void {
    if (pressingChanged) {
      this.groupNotifyCount++;
      const ids = this.#pressing.ids;
      for (const fn of [...this.#pressingListeners]) fn(ids);
    }
    if (looseChanged) {
      this.groupNotifyCount++;
      this.#rebuildLooseGroups();
      const groups = this.#looseGroups;
      for (const fn of [...this.#looseListeners]) fn(groups);
    }
  }

  #rebuildLooseGroups(): void {
    const groups: HomeGroupIds[] = [];
    if (this.#today.ids.length > 0) groups.push({ key: "today", ids: this.#today.ids });
    if (this.#yesterday.ids.length > 0) groups.push({ key: "yesterday", ids: this.#yesterday.ids });
    if (this.#earlier.ids.length > 0) groups.push({ key: "earlier", ids: this.#earlier.ids });
    this.#looseGroups = groups;
  }

  #linkSessionUsage(sessionId: string, nextKey: string): void {
    const prevKey = this.#sessionUsageKey.get(sessionId) ?? "";
    if (prevKey === nextKey) return;
    if (prevKey) {
      const set = this.#usageKeyToSessions.get(prevKey);
      if (set) {
        set.delete(sessionId);
        if (set.size === 0) this.#usageKeyToSessions.delete(prevKey);
      }
    }
    if (nextKey) {
      this.#sessionUsageKey.set(sessionId, nextKey);
      let set = this.#usageKeyToSessions.get(nextKey);
      if (!set) {
        set = new Set();
        this.#usageKeyToSessions.set(nextKey, set);
      }
      set.add(sessionId);
    } else {
      this.#sessionUsageKey.delete(sessionId);
    }
  }

  #unlinkSessionUsage(sessionId: string): void {
    this.#linkSessionUsage(sessionId, "");
  }

  #linkSessionProject(sessionId: string, nextPath: string): void {
    const prevPath = this.#sessionProjectPath.get(sessionId) ?? "";
    if (prevPath === nextPath) return;
    if (prevPath) {
      const set = this.#projectSessions.get(prevPath);
      if (set) {
        set.delete(sessionId);
        if (set.size === 0) {
          this.#projectSessions.delete(prevPath);
          this.#totals.delete(prevPath);
        }
      }
    }
    if (nextPath) {
      this.#sessionProjectPath.set(sessionId, nextPath);
      let set = this.#projectSessions.get(nextPath);
      if (!set) {
        set = new Set();
        this.#projectSessions.set(nextPath, set);
      }
      set.add(sessionId);
    } else {
      this.#sessionProjectPath.delete(sessionId);
    }
  }

  #unlinkSessionProject(sessionId: string): void {
    this.#linkSessionProject(sessionId, "");
  }

  #emitRow(id: string, row: ConversationRow | undefined): void {
    const set = this.#rowListeners.get(id);
    if (!set || set.size === 0) return;
    for (const fn of [...set]) fn(row);
  }

  #emitProject(path: string, project: HomeProject | undefined): void {
    const set = this.#projectListeners.get(path);
    if (!set || set.size === 0) return;
    for (const fn of [...set]) fn(project);
  }

  close(): void {
    if (this.#closed) return;
    this.#closed = true;
    for (const unsub of this.#unsubs) unsub();
    this.#unsubs = [];
    this.#usageUnsub?.();
    this.#usageUnsub = undefined;
    this.#usageStore = undefined;
    this.#rows.clear();
    this.#rowBuckets.clear();
    this.#sessionUsageKey.clear();
    this.#usageKeyToSessions.clear();
    this.#sessionProjectPath.clear();
    this.#projectSessions.clear();
    this.#totals.clear();
    this.#titleListeners.clear();
    this.#pressing.clear();
    this.#today.clear();
    this.#yesterday.clear();
    this.#earlier.clear();
    this.#looseGroups = [];
    this.#projects.clear();
    this.#projectOrder.clear();
    this.#rowListeners.clear();
    this.#projectListeners.clear();
    this.#pressingListeners.clear();
    this.#looseListeners.clear();
    this.#projectOrderListeners.clear();
  }
}
