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
 * Unarchives a Vandra session and, when it belongs to a removed (`hidden`) or
 * unlisted project, adds the project so the conversation appears in Home and
 * the sidebar. Surfaces a `ProjectRestoreError` if restoring the project fails
 * so callers can notify the user and offer a retry.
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
  unarchivingIds: ReadonlySet<string>;
  restoreFailures: readonly ProjectRestoreFailure[];
  retryingRestoreIds: ReadonlySet<string>;
  onUnarchive: (entry: PastSession) => void;
  onRetryRestore?: (failure: ProjectRestoreFailure) => void;
  onDismissRestoreFailure: (failure: ProjectRestoreFailure) => void;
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
  const openingNodes = signal<ReadonlySet<string>>(new Set());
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
    const originNode = props.state.nodeId;
    if (!props.state.connected || openingNodes().has(originNode)) return;
    error.set("");
    const next = new Set(openingNodes());
    next.add(originNode);
    openingNodes.set(next);
    void openMade(props.client.projectSettings.openPast(entry, fork), (id) => {
      if (!disposed && props.client.snapshot.nodeId === originNode) props.onSession(id);
    })
      .catch((cause) => {
        if (!disposed && props.client.snapshot.nodeId === originNode) error.set(errorText(cause));
      })
      .finally(() => {
        if (disposed) return;
        const done = new Set(openingNodes());
        done.delete(originNode);
        openingNodes.set(done);
      });
  };

  return (
    <ArchivePage
      nodeId={props.state.nodeId}
      machines={machines()}
      groups={groups()}
      sort={sort()}
      error={error()}
      restoreFailures={props.restoreFailures}
      retryingRestoreIds={props.retryingRestoreIds}
      busy={openingNodes().has(props.state.nodeId)}
      unarchivingIds={props.unarchivingIds}
      onList={props.onList}
      onNode={props.onNode}
      onSortChange={sort.set}
      onDismissError={() => error.set("")}
      onRetryRestore={props.onRetryRestore}
      onOpenRestoredSession={props.onSession}
      onDismissRestoreFailure={props.onDismissRestoreFailure}
      onOpen={(entry) => openEntry(entry)}
      onUnarchive={props.state.connected ? props.onUnarchive : undefined}
      onFork={props.state.connected ? (entry) => openEntry(entry, true) : undefined}
      onProject={props.onProject}
    />
  );
}
