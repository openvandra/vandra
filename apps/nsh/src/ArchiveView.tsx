import type { PastSession, Project } from "@vandra/app";
import { cleanup, computed, signal } from "nsh";
import {
  type ArchivedSortOrder,
  allArchivedGroups,
  needsProjectRestore,
} from "./client/archived-sessions.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { openMade } from "./notifications.ts";
import { ArchivePage } from "./views/ArchivePage.tsx";
import { sharedText } from "./views/messages.ts";

const errorText = (cause: unknown) => (cause instanceof Error ? cause.message : String(cause));

/**
 * Unarchives a Vandra session and, when it belongs to a removed (`hidden`)
 * project whose directory still exists, restores the project to the sidebar so
 * the conversation does not stay hidden under `removedAt`. If the directory is
 * gone on disk, opens the restored session directly so it stays reachable.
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
    } catch {
      if (client.snapshot.nodeId === nodeId) onOpenSession?.(entry.session);
    }
  } else if (entry.removed && client.snapshot.nodeId === nodeId) {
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
  const unarchiving = signal<ReadonlySet<string>>(new Set());
  const opening = signal(false);
  let disposed = false;
  cleanup(() => {
    disposed = true;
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
        if (!disposed && props.client.snapshot.nodeId === originNode) error.set(errorText(cause));
      })
      .finally(() => {
        if (disposed) return;
        const done = new Set(unarchiving());
        done.delete(id);
        unarchiving.set(done);
      });
  };

  return (
    <ArchivePage
      nodeId={props.state.nodeId}
      machines={machines()}
      groups={groups()}
      sort={sort()}
      error={error()}
      busy={opening()}
      unarchivingIds={unarchiving()}
      onList={props.onList}
      onNode={props.onNode}
      onSortChange={sort.set}
      onDismissError={() => error.set("")}
      onOpen={(entry) => openEntry(entry)}
      onUnarchive={props.state.connected ? unarchiveEntry : undefined}
      onFork={props.state.connected ? (entry) => openEntry(entry, true) : undefined}
      onProject={props.onProject}
    />
  );
}
