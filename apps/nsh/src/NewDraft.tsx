import {
  AgentAppStart,
  type AppProject,
  Button,
  ComposerOptionButton,
  FieldDialog,
  Icon,
  ProjectPicker,
  Text,
} from "agentui/native";
import { batch, cleanup, computed, effect, signal, View } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { compactControls } from "./client/device-os.ts";
import type { PcmCapture } from "./client/dictation.ts";
import { type Checkout, NEW_DRAFT, placeOf, worktreeKey } from "./client/new-start.ts";
import { BranchTaken, containingCheckout } from "./client/worktrees.ts";
import {
  DraftProjects,
  draftProjects,
  type ReadBranches,
  readDraftProject,
  rememberDraftProject,
} from "./DraftProjects.tsx";
import { readerMoved } from "./notifications.ts";
import { type DraftPlace, ProjectComposer } from "./ProjectComposer.tsx";
import { inNewWorktree } from "./shared/lastChoices.ts";
import { worktreeName } from "./shared/worktreeName.ts";
import { disambiguatedMachineNames, MachinePicker } from "./views/MachinePicker.tsx";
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
  readBranches?: ReadBranches;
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
  let disposed = false;
  cleanup(() => {
    disposed = true;
  });
  const start = computed(() => props.client.starts.of(props.state.networkId, NEW_DRAFT));
  const creation = signal(props.client.creation.snapshot);
  if (!phone) cleanup(props.client.creation.watch(creation.set));
  const currentMachine = () =>
    props.state.networkId === props.client.snapshot.networkId &&
    props.state.nodeId === props.client.snapshot.nodeId;
  const locked = () =>
    start().switching() ||
    (!phone &&
      (!currentMachine() ||
        start().sending() ||
        ["pending", "uncertain"].includes(creation().command?.phase ?? "")));
  const chooseProject = (path: string | undefined) => {
    if (path || !phone) start().projects.set(props.state.nodeId, path ?? "");
    else start().projects.delete(props.state.nodeId);
    if (!phone) rememberDraftProject(props.state, path);
    props.onProject(path);
  };
  const editing = signal<WorktreeChoice | undefined>(undefined);
  type Resolution = { path: string; added: string; current: () => boolean };
  const resolved = signal<Resolution | undefined>(undefined);
  const alias = signal<{ path: string; added: string } | undefined>(undefined);
  // Let an open picker or an in-flight send finish writing under the old key.
  effect(() => {
    const next = resolved();
    if (!next || editing() || locked()) return;
    resolved.set(undefined);
    if (!next.current()) return;
    batch(() => {
      alias.set({ path: next.path, added: next.added });
      start().resolveProject(props.state.nodeId, next.path, next.added);
      chooseProject(next.added);
    });
  });
  const pickProject = (path?: string, history?: boolean) => {
    projectOpen.set(false);
    const node = props.state.nodeId;
    if (locked()) return;
    error.set("");
    alias.set(undefined);
    chooseProject(path);
    const wanted = readerMoved();
    if (!path || !history) return;
    const draft = start();
    const current = () =>
      !disposed &&
      wanted() &&
      draft === start() &&
      props.project === path &&
      currentMachine() &&
      node === props.state.nodeId;
    void props.client.addProject(path, node).then(
      (added) => {
        if (current() && added !== path) resolved.set({ path, added, current });
      },
      (cause) => {
        if (current()) error.set(String(cause));
      },
    );
  };
  // The project stays until the machine has changed: a change that fails
  // leaves both as they were.
  const chooseMachine = async (node: string) => {
    if (node === props.state.nodeId) return;
    const going = start();
    const network = props.state.networkId;
    if (locked()) return;
    const online = () =>
      props.client.snapshot.topology.some(
        (item) => item.id === node && item.connection === "connected",
      );
    if (!phone && !online()) return;
    if (props.project) going.projects.set(props.state.nodeId, props.project);
    error.set("");
    going.switching.set(true);
    const wanted = readerMoved();
    try {
      const previous =
        !phone && props.project
          ? (going.projects.get(node) ?? (await readDraftProject(props.state.networkId, node)))
          : undefined;
      if (
        !phone &&
        (disposed || !online() || !currentMachine() || network !== props.state.networkId)
      )
        return;
      await props.toNode(node, wanted);
      if (
        !phone &&
        !disposed &&
        wanted() &&
        props.client.snapshot.nodeId === node &&
        network === props.client.snapshot.networkId
      ) {
        const here = props.client.snapshot;
        const restored = previous
          ? draftProjects(here, props.client.machineSearch.history).find(
              (row) => row.path === previous,
            )
          : undefined;
        props.onProject(restored?.path);
      }
    } catch (cause) {
      if (!disposed && wanted()) error.set(String(cause));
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
  cleanup(worktrees.watch(held.set));
  let read: string | undefined;
  effect(() => {
    if (!phone && (start().switching() || !currentMachine())) return;
    const path = !phone && !props.state.connected ? "" : (props.project ?? "");
    const { networkId, nodeId, connected } = props.state;
    const key = JSON.stringify([networkId, nodeId, path, connected]);
    if (key === read) return;
    read = key;
    void worktrees.select(path);
  });
  cleanup(() => void worktrees.select(""));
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
  const own = computed(() => {
    const { path, checkouts, partial } = held();
    if (path !== props.project) return undefined;
    return phone || partial
      ? checkouts.find((entry) => entry.path === path)
      : containingCheckout(path, checkouts);
  });
  const hasCheckout = () =>
    !!own() ||
    (!phone && held().path === props.project && (held().checkouts.length > 0 || held().partial));
  const creating = computed(
    () =>
      chosen().fresh ??
      (hasCheckout() && inNewWorktree(props.state.sessions, props.project ?? null)),
  );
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
  const editCheckout = () =>
    editing.set({ fresh: creating(), branch: chosen().branch, from: from() });
  if (!phone) {
    let place = placeOf(props.state.nodeId, props.project);
    effect(() => {
      const next = placeOf(props.state.nodeId, props.project);
      if (place === next) return;
      place = next;
      editing.set(undefined);
      projectOpen.set(false);
      machineOpen.set(false);
      error.set("");
    });
  }
  const save = () => {
    const next = editing();
    if (!next || (!phone && locked()) || (next.fresh && !worktreeBranchValid(next.branch))) return;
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
    if (!place.fresh) return project;
    const going = start();
    const network = props.state.networkId;
    const make = () => {
      const { networkId, nodeId } = props.client.snapshot;
      if (networkId !== network || nodeId !== place.node)
        throw new Error("The selected Node changed.");
      return worktrees.make(project, attempt(place), place.from, !!place.branch);
    };
    try {
      return await make();
    } catch (cause) {
      if (place.branch || !(cause instanceof BranchTaken)) throw cause;
      // A name given here is nobody's choice: another does as well.
      going.forget(worktreeKey(place));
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
  const unread = () => (props.project && props.project === held().path ? held().error : "");
  const missingCheckout = () =>
    !phone &&
    held().path === props.project &&
    held().read &&
    !hasCheckout() &&
    chosen().fresh === true;
  const ready = () => props.state.sessionsReady && held().read && held().path === props.project;
  const needsChoice = () =>
    !!props.project && chosen().fresh !== false && (!ready() || !!unread() || missingCheckout());
  const waiting = () => {
    if (start().switching() || (!phone && !currentMachine())) return t("draft.switching");
    if (!needsChoice()) return "";
    return unread() || missingCheckout() ? t("draft.unread") : t("draft.reading");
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

  const machineName = computed(() =>
    phone
      ? props.state.nodeName
      : (disambiguatedMachineNames(props.state.topology).get(props.state.nodeId) ??
        props.state.nodeName),
  );
  const projectName = computed(() => {
    const path = props.project;
    if (!path) return sharedText("draft.none");
    if (!phone) {
      const label = draftProjects(props.state, props.client.machineSearch.history).find(
        (row) => row.path === path,
      );
      if (label?.hint) return `${label.name} · ${label.hint}`;
    }
    return path.split(/[\\/]/).filter(Boolean).at(-1) ?? path;
  });
  const places = (): DraftPlace[] => [
    ...(props.state.topology.length > 1
      ? [
          {
            id: "machine",
            icon: "Laptop" as const,
            label: t("draft.machine"),
            value: machineName(),
            disabled: locked(),
            onPress: () => machineOpen.set(true),
          },
        ]
      : []),
    {
      id: "project",
      icon: "Folder01",
      label: sharedText("draft.project"),
      value: projectName(),
      disabled: locked(),
      onPress: () => {
        projectOpen.set(true);
        if (phone) props.onProjects(true);
      },
    },
    ...(hasCheckout() || (phone && props.project && !held().read)
      ? [
          {
            id: "checkout",
            icon: "GitBranch" as const,
            label: sharedText("draft.checkout"),
            value: creating()
              ? attempt(settled()).branch
              : own()?.branch || (own() ? sharedText("draft.detached") : props.project!),
            disabled: locked(),
            onPress: editCheckout,
          },
        ]
      : []),
  ];
  const made = () => start().made(placeOf(props.state.nodeId, props.project, target()));
  return (
    <AgentAppStart title={made() ? t("draft.madeHeading") : sharedText("draft.heading")}>
      <View class="gap-3">
        <If when={phone && !waiting() && !made()}>
          <Text testID="start-place" size="sm" tone="muted" class="px-4">
            {starts()}
          </Text>
        </If>
        <If when={unread() || missingCheckout()}>
          <View class="flex-row items-center gap-2 px-4">
            <Text size="sm" tone="destructive" class="min-w-0 flex-1">
              {sharedText("draft.checkoutsFailed").replace(
                "{error}",
                () =>
                  unread() ||
                  sharedText("model.unavailableValue").replace(
                    "{name}",
                    sharedText("draft.checkout"),
                  ),
              )}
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
            disabled={!phone && locked()}
            onPress={() => start().choose({ ...unchosen(), fresh: false })}
          >
            {t("draft.useOwn")}
          </Button>
        </If>
        <If when={!phone && held().path === props.project && held().partial}>
          <Text size="sm" tone="muted" class="px-4">
            {sharedText("draft.checkoutsPartial")}
          </Text>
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
          resolvedFrom={alias()?.added === props.project ? alias()?.path : undefined}
          confirm={confirm}
          waiting={waiting()}
          targetKey={target()}
          worktree={creating() ? worktreeKey(settled()) : undefined}
          disabled={!props.state.connected}
          onSession={props.onSession}
          places={places()}
          tools={
            <>
              <If when={phone || props.state.topology.length > 1}>
                <MachinePicker
                  class={phone ? "hidden" : "max-w-24"}
                  showIcon={!phone}
                  disabled={!phone && locked()}
                  machines={props.state.topology}
                  value={props.state.nodeId}
                  open={machineOpen()}
                  onOpenChange={({ open }) => machineOpen.set(open)}
                  onValueChange={(node) => void chooseMachine(node)}
                />
              </If>
              <If
                when={phone}
                else={
                  <Each
                    of={places().filter((item) => item.id !== "machine")}
                    key={(item) => item.id}
                  >
                    {(item) => (
                      <ComposerOptionButton
                        testID={`draft-${item().id}`}
                        chevron
                        class="max-w-32"
                        accessibilityLabel={`${item().label}: ${item().value}`}
                        disabled={locked()}
                        onPress={() => item().onPress()}
                      >
                        <Icon name={item().icon} />
                        <If when={item().id === "checkout" && creating()}>
                          <Icon name="PlusSign" />
                        </If>
                        {item().value}
                      </ComposerOptionButton>
                    )}
                  </Each>
                }
              >
                <ProjectPicker
                  class="hidden"
                  open={projectOpen()}
                  onOpenChange={({ open }) => {
                    projectOpen.set(open);
                    props.onProjects(open);
                  }}
                  projects={props.projects}
                  value={props.project ?? null}
                  onValueChange={({ project }) => chooseProject(project ?? undefined)}
                  disabled={start().switching()}
                />
              </If>
            </>
          }
        />
        <If when={!phone && projectOpen()}>
          <DraftProjects
            client={props.client}
            state={props.state}
            project={props.project}
            readBranches={props.readBranches}
            onPick={pickProject}
            onClose={() => projectOpen.set(false)}
          />
        </If>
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
            <If when={!phone && own() && !editing()?.fresh}>
              <Text size="sm" tone="muted" class="min-w-0 truncate">
                {props.project}
              </Text>
            </If>
          </If>
        </FieldDialog>
      </View>
    </AgentAppStart>
  );
}
