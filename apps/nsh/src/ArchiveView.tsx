import type { PastSession, Project } from "@vandra/app";
import { cleanup, computed, effect, signal } from "nsh";
import {
  type ArchivedSortOrder,
  allArchivedGroups,
  needsProjectRestore,
} from "./client/archived-sessions.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { openMade } from "./notifications.ts";
import { ArchivePage } from "./views/ArchivePage.tsx";
import { sharedText, t } from "./views/messages.ts";
import type { ProjectRestoreFailure } from "./views/PastList.tsx";

const errorText = (cause: unknown) => (cause instanceof Error ? cause.message : String(cause));

export class ProjectRestoreError extends Error {
  readonly path: string;
  readonly sessionId: string;
  readonly causeMessage: string;

  constructor(path: string, sessionId: string, cause: unknown) {
    const causeMessage = errorText(cause);
    super(`${t("archive.restoreProjectFailed")} (${path}): ${causeMessage}`);
    this.name = "ProjectRestoreError";
    this.path = path;
    this.sessionId = sessionId;
    this.causeMessage = causeMessage;
  }
}

export function upsertRestoreFailure(
  list: readonly ProjectRestoreFailure[],
  next: ProjectRestoreFailure,
): ProjectRestoreFailure[] {
  const key = `${next.nodeId}:${next.sessionId}`;
  const out = list.filter((item) => `${item.nodeId}:${item.sessionId}` !== key);
  out.push(next);
  return out;
}

export function removeRestoreFailure(
  list: readonly ProjectRestoreFailure[],
  target: Pick<ProjectRestoreFailure, "nodeId" | "sessionId">,
): ProjectRestoreFailure[] {
  const key = `${target.nodeId}:${target.sessionId}`;
  return list.filter((item) => `${item.nodeId}:${item.sessionId}` !== key);
}

/**
 * Unarchives a Vandra session and, when it belongs to a removed (`hidden`)
 * project, restores the project to the sidebar so the conversation does not
 * stay hidden under `removedAt`. Surfaces a `ProjectRestoreError` if restoring
 * the project fails so callers can notify the user and offer a retry.
 */
export async function unarchivePastEntry(options: {
  client: NativeClient;
  entry: PastSession;
  nodeId: string;
  projects: readonly Project[];
  onOpenSession?: (id: string) => void;
}): Promise<void> {
  const { client, entry, nodeId, projects, onOpenSession } = options;
  if (!entry.session) return;
  await client.unarchiveSession(entry.session, nodeId);
  const restorePath = needsProjectRestore(entry, projects);
  if (restorePath) {
    try {
      await client.addProject(restorePath, nodeId);
    } catch (cause) {
      throw new ProjectRestoreError(restorePath, entry.session, cause);
    }
  } else if (entry.removed && !entry.checkout && client.snapshot.nodeId === nodeId) {
    onOpenSession?.(entry.session);
  }
}

export function ArchiveView(props: {
  client: NativeClient;
  state: Snapshot;
  onList?: () => void;
  onNode: (id: string) => void;
  onSession: (id: string) => void;
  onProject: (path: string) => void;
}) {
  const history = signal(props.client.machineSearch.history);
  cleanup(props.client.machineSearch.watch(history.set));
  cleanup(props.client.machineSearch.hold());

  const sort = signal<ArchivedSortOrder>("newest");
  const error = signal("");
  // Retained per originating Node so switching Nodes mid-unarchive or having
  // concurrent failures never drops a retryable project restoration.
  const restoreFailures = signal<readonly ProjectRestoreFailure[]>([]);
  const retryingRestoreIds = signal<ReadonlySet<string>>(new Set());
  const unarchiving = signal<ReadonlySet<string>>(new Set());
  const opening = signal(false);
  let disposed = false;
  cleanup(() => {
    disposed = true;
  });

  let lastNode = props.state.nodeId;
  effect(() => {
    const nextNode = props.state.nodeId;
    if (nextNode === lastNode) return;
    lastNode = nextNode;
    error.set("");
  });

  const visibleRestoreFailures = computed(() =>
    restoreFailures().filter((failure) => failure.nodeId === props.state.nodeId),
  );

  const groups = computed(() =>
    allArchivedGroups(
      history().get(props.state.nodeId) ?? [],
      props.state.sessions,
      props.state.projects,
      {
        noProjectLabel: sharedText("machine.loose"),
        sort: sort(),
      },
    ),
  );

  const machines = computed(() =>
    props.state.topology.map((machine) => ({
      id: machine.id,
      name: machine.name,
      os: machine.os,
      connected: machine.connection === "connected",
    })),
  );

  const openEntry = (entry: PastSession, fork = false) => {
    if (entry.session && !fork) return props.onSession(entry.session);
    if (!props.state.connected || opening()) return;
    const originNode = props.state.nodeId;
    error.set("");
    opening.set(true);
    void openMade(props.client.projectSettings.openPast(entry, fork), (id) => {
      if (!disposed && props.client.snapshot.nodeId === originNode) props.onSession(id);
    })
      .catch((cause) => {
        if (!disposed && props.client.snapshot.nodeId === originNode) error.set(errorText(cause));
      })
      .finally(() => {
        if (!disposed) opening.set(false);
      });
  };

  const unarchiveEntry = (entry: PastSession) => {
    const id = entry.session;
    if (!id || !props.state.connected || unarchiving().has(id)) return;
    const originNode = props.state.nodeId;
    const projects = props.state.projects;
    error.set("");
    const next = new Set(unarchiving());
    next.add(id);
    unarchiving.set(next);
    void unarchivePastEntry({
      client: props.client,
      entry,
      nodeId: originNode,
      projects,
      onOpenSession: (sessionId) => {
        if (!disposed && props.client.snapshot.nodeId === originNode) props.onSession(sessionId);
      },
    })
      .catch((cause) => {
        if (disposed) return;
        if (cause instanceof ProjectRestoreError) {
          restoreFailures.set(
            upsertRestoreFailure(restoreFailures(), {
              nodeId: originNode,
              path: cause.path,
              sessionId: cause.sessionId,
              message: cause.causeMessage,
            }),
          );
        } else if (props.client.snapshot.nodeId === originNode) {
          error.set(errorText(cause));
        }
      })
      .finally(() => {
        if (disposed) return;
        const done = new Set(unarchiving());
        done.delete(id);
        unarchiving.set(done);
      });
  };

  const retryRestore = (failed: ProjectRestoreFailure) => {
    const key = `${failed.nodeId}:${failed.sessionId}`;
    if (!props.state.connected || retryingRestoreIds().has(key)) return;
    const next = new Set(retryingRestoreIds());
    next.add(key);
    retryingRestoreIds.set(next);
    void props.client
      .addProject(failed.path, failed.nodeId)
      .then(() => {
        if (!disposed) restoreFailures.set(removeRestoreFailure(restoreFailures(), failed));
      })
      .catch((cause) => {
        if (!disposed) {
          restoreFailures.set(
            upsertRestoreFailure(restoreFailures(), { ...failed, message: errorText(cause) }),
          );
        }
      })
      .finally(() => {
        if (disposed) return;
        const done = new Set(retryingRestoreIds());
        done.delete(key);
        retryingRestoreIds.set(done);
      });
  };

  return (
    <ArchivePage
      nodeId={props.state.nodeId}
      machines={machines()}
      groups={groups()}
      sort={sort()}
      error={error()}
      restoreFailures={visibleRestoreFailures()}
      retryingRestoreIds={retryingRestoreIds()}
      busy={opening()}
      unarchivingIds={unarchiving()}
      onList={props.onList}
      onNode={props.onNode}
      onSortChange={sort.set}
      onDismissError={() => error.set("")}
      onRetryRestore={props.state.connected ? retryRestore : undefined}
      onOpenRestoredSession={props.onSession}
      onDismissRestoreFailure={(failure) =>
        restoreFailures.set(removeRestoreFailure(restoreFailures(), failure))
      }
      onOpen={(entry) => openEntry(entry)}
      onUnarchive={props.state.connected ? unarchiveEntry : undefined}
      onFork={props.state.connected ? (entry) => openEntry(entry, true) : undefined}
      onProject={props.onProject}
    />
  );
}
