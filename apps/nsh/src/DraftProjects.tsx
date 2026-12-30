import { Dialog, DialogHeader, DialogTitle, ProjectPicker } from "agentui/native";
import { cleanup, computed, effect, Storage, signal } from "nsh";
import { AddProject } from "./AddProject.tsx";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { reuse } from "./client/reuse.ts";
import { searchProjects } from "./client/search-choices.ts";
import { STORE_TIMEOUT_MS, within } from "./client/timeout.ts";
import { visibleProjects } from "./shared/projectMatch.ts";
import { relative } from "./shared/relativeTime.ts";
import { sharedText } from "./views/messages.ts";
import { projectDetail } from "./views/ProjectDetail.tsx";

const preference = (network: string, node: string) => `draft-project:${network}:${node}`;

export function rememberDraftProject(state: Snapshot, path?: string) {
  void Storage.setItem(preference(state.networkId, state.nodeId), path ?? "").catch(() => {});
}

export function readDraftProject(network: string, node: string) {
  return within(Storage.getItem(preference(network, node)), { ms: STORE_TIMEOUT_MS }).catch(
    () => null,
  );
}

export function draftProjects(state: Snapshot, history: NativeClient["machineSearch"]["history"]) {
  const scratch = state.sessions.filter((session) => session.scratch);
  const directories = new Set(scratch.map((session) => session.cwd));
  const ids = new Set(scratch.map((session) => session.id));
  const past = history
    .get(state.nodeId)
    ?.filter(
      (entry) =>
        !directories.has(entry.cwd) &&
        !directories.has(entry.checkout || entry.cwd) &&
        !ids.has(entry.session),
    );
  return searchProjects(
    [
      {
        key: state.nodeId,
        name: state.nodeName,
        projects: state.projects,
        sessions: state.sessions,
        history: past ?? [],
      },
    ],
    true,
  );
}

export type ReadBranches = (
  paths: readonly string[],
  signal: AbortSignal,
  publish: (values: Map<string, string>) => void,
) => Promise<void>;

export function DraftProjects(props: {
  client: NativeClient;
  state: Snapshot;
  project?: string;
  readBranches?: ReadBranches;
  onPick: (path?: string, history?: boolean) => void;
  onClose: () => void;
}) {
  const node = props.state.nodeId;
  const history = signal(props.client.machineSearch.history);
  cleanup(props.client.machineSearch.watch(history.set));
  cleanup(props.client.machineSearch.hold());
  const query = signal("");
  const browse = signal<string | undefined>(undefined);
  const open = signal(true);
  const rows = computed(() => draftProjects(props.state, history()));
  const matches = computed(() => visibleProjects(rows(), query(), node, "recent"));
  const branches = signal(new Map<string, string>());
  const paths = computed((previous: string[] | undefined) =>
    reuse(
      previous,
      matches()
        .slice(0, 20)
        .map((row) => row.path),
    ),
  );
  effect(() => {
    if (!open() || !props.state.connected || props.state.nodeId !== node) return;
    const controller = new AbortController();
    void props.readBranches?.(paths(), controller.signal, branches.set);
    return () => controller.abort();
  });
  const projects = computed(() =>
    matches().map((row) => ({
      id: row.path,
      path: row.path,
      name: row.name,
      hint: row.hint,
      ...projectDetail(branches().get(row.path), row.active ? relative(row.active) : undefined),
    })),
  );
  return (
    <If
      when={browse() === undefined}
      else={
        <AddProject
          client={props.client}
          node={node}
          nodeName={props.state.nodeName}
          start={browse()}
          onClose={() => {
            query.set("");
            browse.set(undefined);
            open.set(true);
          }}
          onAdded={(path) => props.onPick(path)}
        />
      }
    >
      <Dialog
        open
        size="wide"
        onOpenChange={({ open }) => {
          if (!open) props.onClose();
        }}
      >
        <DialogHeader>
          <DialogTitle text={sharedText("draft.chooseProjectTitle")} />
        </DialogHeader>
        <ProjectPicker
          testID="draft-projects"
          variant="outline"
          open={open()}
          onOpenChange={({ open: next }) => open.set(next)}
          remote
          addable
          labels={{
            none: sharedText("draft.none"),
            search: sharedText("draft.projectSearch"),
            empty: sharedText("projects.noMatches"),
            add: sharedText("draft.browseFolders"),
          }}
          projects={projects()}
          value={props.project ?? null}
          selected={props.project ? { id: props.project, path: props.project } : undefined}
          onQueryChange={({ query: text }) => query.set(text)}
          onValueChange={({ project }) => {
            if (project == null) return props.onPick();
            const row = rows().find((entry) => entry.path === project);
            if (row) props.onPick(row.path, !row.listed);
          }}
          onAddProject={({ query }) => browse.set(query?.trim() || props.project || "")}
        />
      </Dialog>
    </If>
  );
}
