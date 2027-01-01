import { create } from "@bufbuild/protobuf";
import { type PastSession, ProjectSchema } from "@vandra/app";
import {
  AgentAppDock,
  Button,
  Field,
  FieldDialog,
  FieldLabel,
  Input,
  MessageError,
} from "agentui/native";
import { cleanup, computed, effect, signal, View } from "nsh";
import {
  ProjectRestoreError,
  removeRestoreFailure,
  unarchivePastEntry,
  upsertRestoreFailure,
} from "./ArchiveView.tsx";
import { archiveProjectionKey, pastInProject, withArchived } from "./client/archived-sessions.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { openMade } from "./notifications.ts";
import { ProjectComposer } from "./ProjectComposer.tsx";
import { pageMentions } from "./pageMentions.ts";
import { ProjectRestoreBanners, type ProjectRestoreFailure } from "./views/PastList.tsx";
import { ProjectPage } from "./views/ProjectPage.tsx";
import { ScratchPlace } from "./views/ScratchPlace.tsx";
import { byProject, money } from "./views/usage.ts";
import { WorkspaceChoice } from "./views/WorkspaceChoice.tsx";
import { type WorktreeChoice, WorktreePicker } from "./views/WorktreePicker.tsx";

export function ProjectDetails(props: {
  client: NativeClient;
  state: Snapshot;
  path: string;
  onSession: (id: string) => void;
  onStart: (path?: string) => void;
  onDefaults: () => void;
  /** Goes to where models and providers are managed. */
  onManageProviders?: () => void;
}) {
  const manager = props.client.projectSettings;
  const held = signal(manager.snapshot);
  const choice = signal<WorktreeChoice>({ fresh: false, branch: "", from: "" });
  const checkoutPath = signal(props.path);
  const scratchOpen = signal(false);
  const scratchPath = signal("");
  const error = signal("");
  const restoreFailures = signal<readonly ProjectRestoreFailure[]>([]);
  const retryingRestoreIds = signal<ReadonlySet<string>>(new Set());
  const starting = signal(false);
  const unarchiving = signal<ReadonlySet<string>>(new Set());
  let disposed = false;
  cleanup(() => {
    disposed = true;
  });
  cleanup(manager.watch(held.set));
  const mentions = pageMentions(props.client, props.path);
  const searched = signal("");
  let watched = "";
  let online = false;
  effect(() => {
    const next = JSON.stringify([props.state.nodeId, props.path]);
    const reconnect = !online && props.state.connected;
    online = props.state.connected;
    if (next === watched) {
      if (reconnect) void manager.refresh().catch(() => {});
      return;
    }
    watched = next;
    checkoutPath.set(props.path);
    choice.set({ fresh: false, branch: "", from: "" });
    manager.select(true, props.path);
  });
  cleanup(() => manager.select(false));
  const checkout = () =>
    held().worktrees?.checkouts.find((entry) => entry.path === checkoutPath() && !entry.gone);
  // Keep mergedHistory and past stable across active-turn streaming updates on
  // unrelated listed sessions so large histories are not rebuilt and re-sorted.
  const archiveInputs = computed(
    (
      previous:
        | {
            key: string;
            history: typeof held extends () => infer H
              ? H extends { history: infer L }
                ? L
                : never
              : never;
            path: string;
            merged: ReturnType<typeof withArchived>;
            past: ReturnType<typeof pastInProject>;
          }
        | undefined,
    ) => {
      const history = held().history;
      const path = props.path;
      const key = archiveProjectionKey(history, props.state.sessions);
      if (
        previous &&
        previous.history === history &&
        previous.path === path &&
        previous.key === key
      )
        return previous;
      return {
        key,
        history,
        path,
        merged: withArchived(history, props.state.sessions),
        past: pastInProject(history, props.state.sessions, path),
      };
    },
  );
  const mergedHistory = () => archiveInputs().merged;
  const past = () => archiveInputs().past;
  const projectRecord = () => props.state.projects.find((entry) => entry.path === props.path);
  const spent = computed(() => {
    if (!props.state.hours) return undefined;
    const total = byProject(props.state.hours, 0, new Set<string>()).find(
      (entry) => entry.key === props.path,
    );
    return total ? money(total.spent.cost) : undefined;
  });
  const run = (work: Promise<unknown>) => {
    error.set("");
    void work.catch((cause) => error.set(String(cause)));
  };
  const open = (made: Promise<string | undefined>) => run(openMade(made, props.onSession));
  const visibleRestoreFailures = computed(() =>
    restoreFailures().filter(
      (failure) => failure.nodeId === props.state.nodeId && failure.path === props.path,
    ),
  );
  const unarchive = (entry: PastSession) => {
    const id = entry.session;
    if (!id || !available() || unarchiving().has(id)) return;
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
          error.set(cause instanceof Error ? cause.message : String(cause));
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
    if (!available() || retryingRestoreIds().has(key)) return;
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
            upsertRestoreFailure(restoreFailures(), {
              ...failed,
              message: cause instanceof Error ? cause.message : String(cause),
            }),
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
  const connected = () => props.state.connected;
  const available = connected;
  const missing = () => checkoutPath() !== props.path && !checkout();
  const canStart = () =>
    !starting() &&
    !held().pending &&
    !missing() &&
    (!choice().fresh || (available() && !!checkout() && !held().refreshing && !held().error));
  const blocked = (key: string) =>
    ["pending", "uncertain"].includes(held().commands.get(key)?.phase ?? "");
  const baseBranch = () => choice().from || held().worktrees?.main || "";
  const targetKey = () =>
    choice().fresh
      ? JSON.stringify([checkoutPath(), choice().branch, baseBranch()])
      : checkoutPath();
  const prepare = async () =>
    choice().fresh ? (await manager.create(choice().branch, baseBranch())).path : checkoutPath();
  const start = async () => {
    if (!canStart()) return;
    starting.set(true);
    error.set("");
    const target = targetKey();
    const node = props.state.nodeId;
    try {
      const path = await prepare();
      if (
        props.client.snapshot.nodeId === node &&
        target === targetKey() &&
        manager.snapshot.path === props.path
      )
        props.onStart(path);
    } catch (cause) {
      error.set(String(cause));
    } finally {
      starting.set(false);
    }
  };
  const submitField = () => {
    if (!connected() || blocked("scratch") || !scratchPath().trim()) return;
    run(manager.scratch(scratchPath()).then(() => scratchOpen.set(false)));
  };

  return (
    <View class="flex-1 min-h-0">
      <If when={error() || held().error}>
        <MessageError title="Project" description={error() || held().error} />
      </If>
      <If when={visibleRestoreFailures().length > 0}>
        <ProjectRestoreBanners
          failures={visibleRestoreFailures()}
          retryingIds={retryingRestoreIds()}
          onRetry={available() ? retryRestore : undefined}
          onOpenSession={props.onSession}
          onDismiss={(failure) =>
            restoreFailures.set(removeRestoreFailure(restoreFailures(), failure))
          }
        />
      </If>
      <If when={held().error && available()}>
        <Button variant="outline" onPress={() => run(manager.refresh())}>
          Retry checkouts
        </Button>
      </If>
      <Each
        of={[...held().commands].filter(([, command]) => command.phase === "uncertain")}
        key={([key]) => key}
      >
        {(entry) => (
          <View class="flex-row gap-2">
            <Button
              disabled={!props.state.connected}
              onPress={() => open(manager.check(entry()[0]).then(() => manager.opened(entry()[0])))}
            >
              Check unknown project outcome
            </Button>
            <Button
              variant="ghost"
              onPress={() => {
                manager.abandon(entry()[0]);
                error.set("");
              }}
            >
              Dismiss
            </Button>
          </View>
        )}
      </Each>
      <If when={held().commands.get(props.path)?.phase === "pending"}>
        <Button variant="outline" onPress={() => manager.stopRemoval(props.path)}>
          Stop waiting for project removal
        </Button>
      </If>
      <ProjectPage
        project={projectRecord() ?? create(ProjectSchema, { path: props.path })}
        synced={props.state.connected}
        sessions={props.state.sessions}
        requests={props.state.requests}
        past={past()}
        onPast={available() ? (entry) => open(manager.openPast(entry)) : undefined}
        onUnarchivePast={available() ? unarchive : undefined}
        unarchivingIds={unarchiving()}
        pastBusy={[...held().commands.values()].some(
          (command) =>
            command.operation === "open" &&
            (command.phase === "pending" || command.phase === "uncertain"),
        )}
        onForkPast={available() ? (entry) => open(manager.openPast(entry, true)) : undefined}
        mentions={mentions.found(searched(), props.state.sessions, mergedHistory())}
        onSearch={(text) => {
          searched.set(text);
          mentions.search(text);
        }}
        onOpenMention={(mention) => {
          const target = mention.target;
          if ("session" in target) return props.onSession(target.session);
          const entry = mergedHistory().find((p) => p.id === target.past);
          if (entry && available()) open(manager.openPast(entry));
        }}
        usage={props.state.usage}
        spent={spent()}
        branch={checkout()?.branch}
        machine={props.state.nodeName}
        onSession={props.onSession}
        onRemove={
          connected() && !blocked(props.path) && projectRecord() && !projectRecord()?.hidden
            ? (path) => run(manager.remove(path))
            : undefined
        }
        defaults={
          <Button variant="ghost" onPress={props.onDefaults}>
            Session defaults
          </Button>
        }
        composer={
          <View class="gap-3">
            <If when={(held().worktrees?.checkouts.length ?? 0) > 1}>
              <WorkspaceChoice
                title="Checkout"
                value={checkoutPath()}
                items={(held().worktrees?.checkouts ?? [])
                  .filter((entry) => !entry.gone)
                  .map((entry) => ({ value: entry.path, label: entry.branch || entry.path }))}
                onValueChange={checkoutPath.set}
              />
            </If>
            <If when={missing()}>
              <Button variant="outline" onPress={() => checkoutPath.set(props.path)}>
                Use the project's own directory
              </Button>
            </If>
            <If when={checkout() || !held().worktrees || choice().fresh}>
              <WorktreePicker
                checkout={checkout() ?? { path: props.path, branch: props.path }}
                branches={held().worktrees?.branches ?? []}
                value={choice()}
                onChange={choice.set}
                partial={held().worktrees?.partial}
              />
            </If>
            <Button
              testID="project-new-conversation"
              disabled={!canStart()}
              onPress={() => {
                void start();
              }}
            >
              New conversation
            </Button>
            <ScratchPlace
              path={held().scratch}
              onChoose={(path) => {
                scratchPath.set(path);
                scratchOpen.set(true);
              }}
            />
          </View>
        }
      />
      <AgentAppDock>
        <ProjectComposer
          onManageProviders={props.onManageProviders}
          client={props.client}
          state={props.state}
          prepare={prepare}
          targetKey={targetKey()}
          project={props.path}
          disabled={!available() || !canStart()}
          onSession={props.onSession}
        />
      </AgentAppDock>
      <FieldDialog
        open={scratchOpen()}
        onOpenChange={({ open: next }) => scratchOpen.set(next)}
        title="Scratch location"
        labels={{ save: "Save", cancel: "Cancel" }}
        pending={held().commands.get("scratch")?.phase === "pending"}
        canSave={connected() && !blocked("scratch") && !!scratchPath().trim()}
        onSave={submitField}
      >
        <If when={scratchOpen()}>
          <Field>
            <FieldLabel text="Directory on the Node" />
            <If when={held().commands.get("scratch")?.phase === "uncertain"}>
              <View class="flex-row gap-2">
                <Button
                  onPress={() =>
                    run(
                      manager.check("scratch").then(() => {
                        if (manager.snapshot.commands.get("scratch")?.phase === "accepted")
                          scratchOpen.set(false);
                      }),
                    )
                  }
                >
                  Check again
                </Button>
                <Button variant="ghost" onPress={() => manager.abandon("scratch")}>
                  Dismiss
                </Button>
              </View>
            </If>
            <Input
              testID="scratch-path"
              value={scratchPath()}
              onValueChange={(event) => scratchPath.set(event.value)}
              onSubmit={submitField}
            />
          </Field>
        </If>
      </FieldDialog>
    </View>
  );
}
