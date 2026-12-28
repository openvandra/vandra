import {
  AgentAppStart,
  type AppProject,
  Button,
  FieldDialog,
  ProjectPicker,
  Text,
} from "agentui/native";
import { cleanup, computed, effect, signal, View } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { compactControls } from "./client/device-os.ts";
import type { PcmCapture } from "./client/dictation.ts";
import { type Checkout, NEW_DRAFT, placeOf, worktreeKey } from "./client/new-start.ts";
import { BranchTaken } from "./client/worktrees.ts";
import { readerMoved } from "./notifications.ts";
import { type DraftPlace, ProjectComposer } from "./ProjectComposer.tsx";
import { inNewWorktree } from "./shared/lastChoices.ts";
import { worktreeName } from "./shared/worktreeName.ts";
import { MachinePicker } from "./views/MachinePicker.tsx";
import { sharedText, t } from "./views/messages.ts";
import {
  type WorktreeChoice,
  WorktreePicker,
  worktreeBranchValid,
} from "./views/WorktreePicker.tsx";

// NewDraft is a new conversation and where it starts: the machine, the project
// there, and the project's own checkout or a new worktree. A phone chooses each
// from the composer's options.
export function NewDraft(props: {
  client: NativeClient;
  state: Snapshot;
  project?: string;
  onProject: (path: string | undefined) => void;
  // toNode goes to node's machine, if that is still wanted once it can.
  toNode: (node: string, wanted: () => boolean) => Promise<void>;
  projects: AppProject[];
  onProjects: (open: boolean) => void;
  onSession: (id: string) => void;
  /** Goes to where models and providers are managed. */
  onManageProviders?: () => void;
  capture?: PcmCapture;
}) {
  const phone = compactControls();
  const { worktrees } = props.client;
  const machineOpen = signal(false);
  const projectOpen = signal(false);
  const error = signal("");
  const start = computed(() => props.client.starts.of(props.state.networkId, NEW_DRAFT));
  const chooseProject = (path: string | undefined) => {
    if (path) start().projects.set(props.state.nodeId, path);
    else start().projects.delete(props.state.nodeId);
    props.onProject(path);
  };
  // The project stays until the machine has changed: a change that fails
  // leaves both as they were.
  const chooseMachine = async (node: string) => {
    if (node === props.state.nodeId) return;
    const going = start();
    if (going.switching()) return;
    if (props.project) going.projects.set(props.state.nodeId, props.project);
    error.set("");
    going.switching.set(true);
    const wanted = readerMoved();
    try {
      await props.toNode(node, wanted);
    } catch (cause) {
      if (wanted()) error.set(String(cause));
    } finally {
      going.switching.set(false);
    }
  };
  if (phone) {
    let at = props.state.nodeId;
    if (props.project) start().projects.set(at, props.project);
    effect(() => {
      const node = props.state.nodeId;
      if (node === at) return;
      at = node;
      props.onProject(start().projects.get(node));
    });
  }

  const held = signal(worktrees.snapshot);
  if (phone) {
    cleanup(worktrees.watch(held.set));
    let read: string | undefined;
    effect(() => {
      const path = props.project ?? "";
      const key = JSON.stringify([props.state.nodeId, path, props.state.connected]);
      if (key === read) return;
      read = key;
      void worktrees.select(path);
    });
    cleanup(() => void worktrees.select(""));
  }
  const unchosen = (): Checkout => ({
    node: props.state.nodeId,
    project: props.project ?? "",
    branch: "",
    from: "",
  });
  const chosen = () => {
    const at = unchosen();
    const same = (entry: Checkout) => entry.node === at.node && entry.project === at.project;
    return start().choices().find(same) ?? at;
  };
  const own = () => {
    const { path, checkouts } = held();
    if (path !== props.project) return undefined;
    return checkouts.find((entry) => entry.path === path);
  };
  const creating = () =>
    chosen().fresh ?? (!!own() && inNewWorktree(props.state.sessions, props.project ?? null));
  const from = () => chosen().from || held().main || own()?.branch || "";
  // What is chosen, with what it leaves out filled in.
  const settled = () => ({ ...chosen(), fresh: creating(), from: from() });
  // A new worktree's branch is named here when the user does not: one the Node
  // names could not be looked for when its answer is lost.
  const attempt = (place: Checkout) =>
    start().attempt(
      worktreeKey(place),
      () =>
        place.branch ||
        `${worktreeName(new Date(), new Set(held().branches))}-${Math.random().toString(36).slice(2, 6).padEnd(4, "0")}`,
    );
  const target = () => {
    const { branch, from } = settled();
    return creating() ? JSON.stringify([branch, from]) : "";
  };

  // What the open page holds, chosen once it is saved.
  const editing = signal<WorktreeChoice | undefined>(undefined);
  const save = () => {
    const next = editing();
    if (!next || (next.fresh && !worktreeBranchValid(next.branch))) return;
    start().choose({ ...unchosen(), ...next });
    editing.set(undefined);
  };

  // The worktree made for a message that then failed serves its next sending.
  const prepare = async () => {
    const project = props.project ?? "";
    if (!project) return "";
    // Sending settles it: what is read later does not move the message.
    const place = settled();
    start().choose(place);
    if (!place.fresh) return own()?.path ?? project;
    const make = () => worktrees.make(project, attempt(place), place.from, !!place.branch);
    try {
      return await make();
    } catch (cause) {
      if (place.branch || !(cause instanceof BranchTaken)) throw cause;
      // A name given here is nobody's choice: another does as well.
      start().forget(worktreeKey(place));
      return make();
    }
  };
  const confirm = () => {
    const going = start();
    const place = settled();
    const key = worktreeKey(place);
    const fresh = props.project && place.fresh;
    return async (session: string) => {
      const made = fresh ? going.attempt(key, () => place.branch) : undefined;
      if (!made?.unproven) return;
      if (props.client.snapshot.nodeId !== place.node)
        throw new Error("The selected Node changed. Review the worktree and send again.");
      const whole = await worktrees.whole(session);
      if (whole === "unread")
        throw new Error(
          `The worktree ${made.branch} (${made.path}) is not ready: its files may still be being written. Nothing was sent. Send again in a moment; if it stays so, choose another checkout or branch name.`,
        );
      if (!whole) {
        going.forget(key);
        if (props.client.snapshot.nodeId === place.node)
          await props.client.archiveSession(session).catch(() => {});
        throw new Error(
          `The worktree ${made.branch} (${made.path}) was cut short and is missing files. Nothing was sent. ${place.branch ? "Choose another name" : "Send again"} to make another.`,
        );
      }
      made.unproven = false;
    };
  };

  // Which checkout is the project's, and whether its conversations start in new
  // ones, are for the Node to say: until then this could start in the wrong one.
  const unread = () =>
    phone && props.project && props.project === held().path ? held().error : "";
  const needsChoice = () =>
    phone &&
    !!props.project &&
    chosen().fresh !== false &&
    (!held().read || !!unread() || !props.state.sessionsReady);
  const waiting = () => {
    if (start().switching()) return t("draft.switching");
    if (!phone || !props.project || chosen().fresh === false) return "";
    if (unread()) return t("draft.unread");
    return props.state.sessionsReady && held().read && held().path === props.project
      ? ""
      : t("draft.reading");
  };
  const starts = () => {
    const machine = props.state.nodeName;
    if (!props.project) return t("draft.startsNone").replace("{machine}", () => machine);
    const place = settled();
    return creating()
      ? t("draft.startsNew")
          .replace("{branch}", () => attempt(place).branch)
          .replace("{from}", () => place.from)
          .replace("{machine}", () => machine)
      : t("draft.startsOwn")
          .replace("{path}", () => own()?.path ?? props.project!)
          .replace("{machine}", () => machine);
  };

  const places = (): DraftPlace[] => [
    ...(props.state.topology.length > 1
      ? [
          {
            id: "machine",
            icon: "Laptop" as const,
            label: t("draft.machine"),
            value: props.state.nodeName,
            disabled: start().switching(),
            onPress: () => machineOpen.set(true),
          },
        ]
      : []),
    {
      id: "project",
      icon: "Folder01",
      label: sharedText("draft.project"),
      value: props.project?.split(/[\\/]/).filter(Boolean).at(-1) ?? sharedText("draft.none"),
      disabled: start().switching(),
      onPress: () => {
        projectOpen.set(true);
        props.onProjects(true);
      },
    },
    ...(own() || (props.project && !held().read)
      ? [
          {
            id: "checkout",
            icon: "GitBranch" as const,
            label: sharedText("draft.checkout"),
            value: creating()
              ? attempt(settled()).branch
              : own()?.branch || (own() ? sharedText("draft.detached") : props.project!),
            disabled: start().switching(),
            onPress: () =>
              editing.set({ fresh: creating(), branch: chosen().branch, from: from() }),
          },
        ]
      : []),
  ];
  const made = () =>
    start().made(placeOf(props.state.nodeId, props.project, phone ? target() : undefined));
  return (
    <AgentAppStart title={made() ? t("draft.madeHeading") : sharedText("draft.heading")}>
      <View class="gap-3">
        <If when={phone && !waiting() && !made()}>
          <Text testID="start-place" size="sm" tone="muted" class="px-4">
            {starts()}
          </Text>
        </If>
        <If when={unread()}>
          <View class="flex-row items-center gap-2 px-4">
            <Text size="sm" tone="destructive" class="min-w-0 flex-1">
              {sharedText("draft.checkoutsFailed").replace("{error}", () => unread())}
            </Text>
            <Button variant="outline" size="sm" onPress={() => void worktrees.refresh()}>
              {sharedText("draft.retry")}
            </Button>
          </View>
        </If>
        <If when={needsChoice()}>
          <Button
            variant="outline"
            size="sm"
            class="mx-4"
            onPress={() => start().choose({ ...unchosen(), fresh: false })}
          >
            {t("draft.useOwn")}
          </Button>
        </If>
        <ProjectComposer
          onManageProviders={props.onManageProviders}
          capture={props.capture}
          client={props.client}
          state={props.state}
          // One message is written here, wherever it is then started.
          draft={NEW_DRAFT}
          prepare={prepare}
          project={props.project}
          confirm={phone ? confirm : undefined}
          waiting={waiting()}
          targetKey={phone ? target() : undefined}
          worktree={phone && creating() ? worktreeKey(settled()) : undefined}
          disabled={!props.state.connected}
          onSession={props.onSession}
          places={phone ? places() : undefined}
          tools={
            <>
              <If when={phone}>
                <MachinePicker
                  class="hidden"
                  machines={props.state.topology}
                  value={props.state.nodeId}
                  open={machineOpen()}
                  onOpenChange={({ open }) => machineOpen.set(open)}
                  onValueChange={(node) => void chooseMachine(node)}
                />
              </If>
              <ProjectPicker
                class={phone ? "hidden" : undefined}
                open={phone ? projectOpen() : undefined}
                onOpenChange={({ open }) => {
                  projectOpen.set(open);
                  props.onProjects(open);
                }}
                projects={props.projects}
                value={props.project ?? null}
                onValueChange={({ project }) => chooseProject(project ?? undefined)}
                disabled={start().switching()}
              />
            </>
          }
        />
        <If when={error()}>
          <Text size="sm" tone="destructive" class="px-4">
            {error()}
          </Text>
        </If>
        <FieldDialog
          open={!!editing()}
          onOpenChange={({ open }) => {
            if (!open) editing.set(undefined);
          }}
          title={sharedText("draft.checkout")}
          labels={{ save: "Save", cancel: "Cancel" }}
          canSave={!editing()?.fresh || worktreeBranchValid(editing()!.branch)}
          onSave={save}
        >
          <If when={editing() && props.project}>
            <WorktreePicker
              checkout={own() ?? { path: props.project!, branch: props.project! }}
              branches={held().branches}
              value={editing()!}
              placeholder={attempt({ ...unchosen(), from: editing()!.from }).branch}
              partial={held().partial}
              onChange={editing.set}
            />
          </If>
        </FieldDialog>
      </View>
    </AgentAppStart>
  );
}
