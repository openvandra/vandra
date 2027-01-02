import {
  Button,
  type ComposerPart,
  ComposerPinned,
  ComposerTools,
  type IconName,
  Text,
} from "agentui/native";
import { cleanup, computed, effect, type JSX, signal, View } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { compactControls } from "./client/device-os.ts";
import type { PcmCapture } from "./client/dictation.ts";
import { draftAgentFallback, nativeDraftChoices } from "./client/draft-choices.ts";
import { MAX_FILES, OWN_FILES, validateMessage } from "./client/files.ts";
import { untouched } from "./client/latest-session.ts";
import { replacements } from "./client/list-updates.ts";
import {
  boundDraftChoices,
  type Created,
  placeOf,
  sessionMatchesDraft,
} from "./client/new-start.ts";
import { ownModelUnavailable } from "./client/own-model.ts";
import { reuse } from "./client/reuse.ts";
import { ComposerFiles } from "./composer-files.ts";
import { sentComposerMessage } from "./composer-suggestions.ts";
import { dictation } from "./dictation.ts";
import { draftBox, recoverDraft } from "./draft-box.ts";
import { appendDraftParts } from "./draft-parts.ts";
import { localSendsFor } from "./local-sends.ts";
import { askForNotices } from "./notifications.ts";
import { fileError, pickComposerFiles } from "./pick-composer-files.ts";
import {
  defaultPermissionPreference,
  enterSends,
  preferencesError,
  preferencesStatus,
  reloadPreferences,
} from "./preferences.ts";
import { type ComposerWork, sendBlocked } from "./send-blocked.ts";
import { draftPermissionIssue, resolveUnifiedPermission } from "./shared/defaultPermission.ts";
import { type DraftChoices, draftAccountIssue } from "./shared/draftChoices.ts";
import { UploadLine, uploadLine } from "./UploadLine.tsx";
import { AgentModelPicker } from "./views/AgentModelPicker.tsx";
import { AsideKeyboard } from "./views/AsideKeyboard.tsx";
import { choiceDisplayLabel, draftSelectableAgents } from "./views/agentModels.ts";
import { sharedText, t } from "./views/messages.ts";
import { NewConversationComposer } from "./views/NewConversationComposer.tsx";
import { WorkspaceChoice } from "./views/WorkspaceChoice.tsx";

export type DraftPlace = {
  id: string;
  icon: IconName;
  label: string;
  value: string;
  onPress: () => void;
  disabled?: boolean;
};

export function ProjectComposer(props: {
  client: NativeClient;
  state: Snapshot;
  prepare: () => Promise<string>;
  // confirm is taken as a message starts to go out; what it returns looks at the
  // conversation made, before anything is said there, and fails when it must not
  // be used.
  confirm?: () => (session: string) => Promise<void>;
  // waiting says why where it starts is not known yet.
  waiting?: string;
  project?: string;
  resolvedFrom?: string;
  targetKey?: string;
  // worktree names the attempt whose new worktree this starts in, if any.
  worktree?: string;
  disabled: boolean;
  onSession: (id: string) => void;
  /** Goes to where models and providers are managed. */
  onManageProviders?: () => void;
  // draft names the box whose unsent message this shows; the project's own
  // on this Node without one.
  draft?: string;
  // tools choose where the conversation starts. A phone opens them from the
  // composer's options, through the rows that places describe.
  tools?: JSX.Element;
  places?: DraftPlace[];
  capture?: PcmCapture;
}) {
  const phone = compactControls();
  const voice = dictation(props.client, props.capture);
  const box = () => props.draft ?? `${props.state.nodeId}/new/${props.project ?? ""}`;
  // What this message already made outlives the page.
  const start = computed(() => props.client.starts.of(props.state.networkId, box()));
  // What was picked is kept on NewStart per machine so returning to a draft
  // remembers the chosen agent/account/model without leaking to other Nodes.
  const picked = () => start().picked(props.state.nodeId);
  const pick = (choices: Partial<DraftChoices>) => start().pick(props.state.nodeId, choices);
  // Draft defaults depend on preferences and project membership, never on
  // a title change or a streaming conversation's activity.
  let last: Snapshot["sessions"] = [];
  const history = computed((previous: Snapshot["sessions"] | undefined) => {
    const here = props.state.sessions;
    const stable = replacements(last, here)?.every(
      ({ before, after }) =>
        before.id === after.id &&
        before.parent === after.parent &&
        before.createdMs === after.createdMs &&
        before.cwd === after.cwd &&
        before.checkout === after.checkout &&
        before.agent === after.agent &&
        before.provider === after.provider &&
        before.model === after.model &&
        before.effort === after.effort &&
        before.permission === after.permission,
    );
    last = here;
    return previous && stable ? previous : here;
  });
  const selectableAgents = computed(() => draftSelectableAgents(props.state.agents));
  const choices = computed((previous: ReturnType<typeof nativeDraftChoices> | undefined) =>
    reuse(
      previous,
      nativeDraftChoices(
        selectableAgents(),
        props.state.providers,
        history(),
        props.project,
        picked(),
        props.state.agents,
        defaultPermissionPreference(),
      ),
    ),
  );
  const agentFallback = () => {
    const notice = draftAgentFallback(props.state.agents, picked().agent, choices().agent);
    return notice
      ? t("draft.agentSwitched").replace("{from}", notice.from).replace("{to}", notice.to)
      : "";
  };
  const place = () => placeOf(props.state.nodeId, props.project, props.targetKey);
  const attaching = signal(false);
  const checking = signal(false);
  const work = (): ComposerWork => {
    if (start().sending()) return "sending";
    if (attaching()) return "attaching";
    return checking() ? "checking" : "";
  };
  const busy = () => !!work();
  const modelOpen = signal(false);
  const pinnedOpen = signal(false);
  const permissionOpen = signal(false);
  const error = signal("");
  // Why files were not attached: gone once the draft is another.
  const unattached = signal("");
  // left says why a conversation was let go of. That changes where the message
  // goes, which takes an error away.
  const left = signal("");
  const created = () => start().made(place());
  const creation = signal(props.client.creation.snapshot);
  cleanup(props.client.creation.watch(creation.set));
  const files = new ComposerFiles();
  const uploading = uploadLine();
  const draft = draftBox({
    drafts: props.client.drafts,
    files,
    network: () => props.state.networkId,
    key: box,
  });
  const value = draft.value;
  let disposed = false;
  cleanup(() => {
    disposed = true;
    files.clear();
  });
  const context = () => ({
    network: props.state.networkId,
    box: box(),
    node: props.state.nodeId,
    project: props.project,
    target: props.targetKey,
    selection: props.state.selected,
  });
  let scope = context();
  effect(() => {
    const next = context();
    const sameDraft = scope.network === next.network && scope.box === next.box;
    const sameTarget =
      sameDraft &&
      scope.node === next.node &&
      scope.target === next.target &&
      scope.selection === next.selection;
    if (sameTarget && scope.project === next.project) return;
    const resolved =
      sameTarget && scope.project !== undefined && scope.project === props.resolvedFrom;
    scope = next;
    checking.set(false);
    if (!resolved) error.set("");
    if (!sameDraft) {
      attaching.set(false);
      unattached.set("");
    }
  });
  // The client can switch selection before the next frame publishes its snapshot.
  const active = (attempt: typeof scope) =>
    !disposed &&
    scope === attempt &&
    attempt.network === props.client.snapshot.networkId &&
    attempt.box === box() &&
    attempt.project === props.project &&
    attempt.target === props.targetKey &&
    attempt.node === props.client.snapshot.nodeId &&
    attempt.selection === props.client.snapshot.selected;
  const listed = (made: Created) => props.state.sessions.find((entry) => entry.id === made.id);
  // While a prepared session exists for this place, display and validate
  // against that session's bound target instead of a pick made on another project.
  const effectiveChoices = () => {
    const made = created();
    return boundDraftChoices(choices(), made, made ? listed(made) : undefined);
  };
  const agent = () =>
    selectableAgents().find((item) => item.id === effectiveChoices().agent) ??
    props.state.agents.find((item) => item.id === effectiveChoices().agent);
  // Until a creation's outcome is known, where it was asked for stays chosen.
  const unsettled = () => ["pending", "uncertain"].includes(creation().command?.phase ?? "");
  const blocked = () => !props.state.connected || props.disabled || busy() || unsettled();
  const fixed = () => unsettled() || !!created();
  const ownBlocked = () => ownModelUnavailable(agent(), effectiveChoices().provider);
  const accountIssue = () =>
    draftAccountIssue(agent(), props.state.providers, effectiveChoices().provider);
  const permissionIssue = () =>
    draftPermissionIssue(agent(), effectiveChoices().permission, defaultPermissionPreference());
  // A conversation made for a message is only for that one: it goes with the
  // words, once nothing is on its way or unknown.
  effect(() => {
    const going = start();
    if (going.sending() || unsettled() || !draft.empty()) return;
    left.set("");
    if (going.created().length || going.pending || going.asked()) going.abandon();
  });
  // One that was used or put away meanwhile is not this message's any more.
  effect(() => {
    const { connected, sessionsReady, nodeId } = props.state;
    const going = start();
    if (!connected || !sessionsReady || going.sending()) return;
    for (const made of going.created()) {
      const session = made.node === nodeId ? listed(made) : undefined;
      if (session && !untouched(session)) going.leave(made);
    }
  });
  const waiting = () =>
    props.waiting || (created() && !props.state.sessionsReady ? t("draft.looking") : "");
  const reason = () =>
    sendBlocked({
      connected: props.state.connected,
      disabled: props.disabled,
      work: work(),
      creation: creation().command?.phase,
      ownBlocked: !created() && ownBlocked(),
      accountIssue: !created() ? accountIssue() : undefined,
      permissionIssue: !created() ? permissionIssue() : undefined,
      preferencesStatus: !created() ? preferencesStatus() : undefined,
      preferencesError: !created() ? preferencesError() : undefined,
      waiting: waiting(),
    });
  const send = async (next: ComposerPart[], talk = false) => {
    const owns = localSendsFor(props.client).ownership(props.state.networkId, props.state.nodeId);
    const keepTalk = (attempt?: typeof scope, originKey?: string) => {
      if (!talk || !owns()) return;
      if (!attempt || active(attempt)) {
        if (!disposed) value.set(appendDraftParts(next, value()));
        return;
      }
      if (!originKey) return;
      recoverDraft(props.client.drafts, originKey, next);
    };
    // Beside the composer, `reason` says why these cannot send.
    if (
      blocked() ||
      waiting() ||
      (!created() &&
        (preferencesStatus() !== "ready" ||
          ownBlocked() ||
          !!accountIssue() ||
          !!permissionIssue()))
    ) {
      keepTalk();
      return;
    }
    if (!active(scope)) {
      keepTalk();
      error.set(sharedText("draft.catchingUp"));
      return;
    }
    const attempt = scope;
    const originKey = `${props.state.networkId}/${box()}`;
    const client = props.client;
    const settings = { ...effectiveChoices() };
    const capturedDefaultPermission = defaultPermissionPreference();
    const hasExplicitPermission =
      Boolean(picked().permission) && picked().permission === settings.permission;
    // Words talked are sent alone; the draft and its attachments stay in the box.
    const delivered = talk ? undefined : draft.sending();
    const going = start();
    const at = place();
    const { worktree } = props;
    const confirm = props.confirm?.();
    going.sending.set(true);
    error.set("");
    unattached.set("");
    left.set("");
    try {
      const attachments = talk ? [] : files.files(next);
      const text = sentComposerMessage(next.filter((part) => !part.attachment));
      validateMessage(text, attachments);
      const made = going.made(at);
      let id = made?.id;
      if (made) {
        const session = await client.latestSession(made.id);
        if (!active(attempt)) {
          keepTalk(attempt, originKey);
          return;
        }
        if (!session || !untouched(session)) {
          going.leave(made);
          keepTalk(attempt, originKey);
          left.set(t("draft.left"));
          return;
        }
        if (!going.matches(made, worktree)) {
          going.leave(made);
          keepTalk(attempt, originKey);
          left.set(sharedText("draft.directoryChanged"));
          return;
        }
        if (!sessionMatchesDraft(session, settings)) {
          going.leave(made);
          keepTalk(attempt, originKey);
          left.set(t("draft.destinationChanged"));
          return;
        }
        const liveAgent = client.snapshot.agents.find((item) => item.id === session.agent);
        if (
          !liveAgent ||
          ownModelUnavailable(liveAgent, session.provider) ||
          draftAccountIssue(liveAgent, client.snapshot.providers, session.provider)
        ) {
          going.leave(made);
          keepTalk(attempt, originKey);
          left.set(t("draft.destinationChanged"));
          return;
        }
      }
      if (!id) {
        const checkAccount = () => {
          const prefStatus = preferencesStatus();
          if (prefStatus === "loading") throw new Error(t("defaultPermission.loading"));
          if (prefStatus === "saving") throw new Error(t("defaultPermission.saving"));
          if (prefStatus === "error") {
            const base = t("defaultPermission.loadFailed");
            throw new Error(preferencesError() ? `${base} (${preferencesError()})` : base);
          }
          if (!hasExplicitPermission && defaultPermissionPreference() !== capturedDefaultPermission)
            throw new Error(t("draft.destinationChanged"));
          const current = client.snapshot;
          const agent = current.agents.find((item) => item.id === settings.agent);
          if (!agent || ownModelUnavailable(agent, settings.provider))
            throw new Error(sharedText("draft.chooseAnotherModel"));
          const issue = draftAccountIssue(agent, current.providers, settings.provider);
          if (issue === "signedOut") throw new Error(sharedText("draft.accountSignedOut"));
          if (issue === "missing") throw new Error(sharedText("draft.accountRemoved"));
          if (
            settings.permission &&
            !agent.permissions.some((level) => level.id === settings.permission)
          )
            throw new Error(t("draft.destinationChanged"));
          if (!hasExplicitPermission) {
            const resolved = resolveUnifiedPermission(agent, defaultPermissionPreference());
            if (resolved.kind === "matched" && resolved.id !== settings.permission)
              throw new Error(t("draft.destinationChanged"));
            if (resolved.kind === "unsupported")
              throw new Error(
                agent.permissions.length === 0
                  ? t("defaultPermission.unavailable")
                  : t("defaultPermission.unsupported"),
              );
          }
          const permIssue = draftPermissionIssue(
            agent,
            settings.permission,
            defaultPermissionPreference(),
          );
          if (permIssue === "unsupported") throw new Error(t("defaultPermission.unsupported"));
          if (permIssue === "unavailable") throw new Error(t("defaultPermission.unavailable"));
        };
        checkAccount();
        const path = await props.prepare();
        if (!active(attempt)) {
          keepTalk(attempt, originKey);
          return;
        }
        checkAccount();
        const result = client.creation.create(path, settings.agent, settings);
        const next = {
          place: at,
          node: attempt.node,
          path,
          worktree,
          agent: settings.agent,
          provider: settings.provider,
          model: settings.model,
        };
        going.pending = { ...next, id: client.creation.snapshot.session ?? "" };
        id = await result;
        if (!owns()) return;
        going.keep({ ...next, id });
      }
      if (confirm) await confirm(id);
      if (!owns()) return;
      // Delivery belongs to the original Node and session even after navigation.
      const { upload, done } = uploading.start(attachments);
      await client
        .sendTo(id, text, attachments, false, attempt.node, upload, undefined, owns)
        .finally(done);
      askForNotices();
      const shown = active(attempt);
      delivered?.();
      going.reset();
      if (!shown) return;
      props.onSession(id);
    } catch (cause) {
      keepTalk(attempt, originKey);
      if (active(attempt)) error.set(String(cause));
    } finally {
      going.sending.set(false);
    }
  };
  const checkCreation = async () => {
    const attempt = scope;
    const going = start();
    const { pending } = going;
    checking.set(true);
    try {
      const id = await props.client.creation.check();
      if (id && id === pending?.id) going.keep(pending);
      if (!active(attempt)) return;
      if (creation().command?.phase === "rejected") error.set(creation().command?.error ?? "");
      if (id && id === pending?.id && created()) error.set(sharedText("draft.created"));
    } catch (cause) {
      if (active(attempt)) error.set(String(cause));
    } finally {
      if (active(attempt)) checking.set(false);
    }
  };
  const goesTo = () => {
    const made = created();
    if (!made) return "";
    const words = made.path ? t("draft.goesTo") : t("draft.goesToNone");
    return words
      .replace("{title}", () => listed(made)?.title || t("draft.title"))
      .replace("{path}", () => made.path)
      .replace("{machine}", () => props.state.nodeName);
  };
  const Model = (view: { class?: string; open: boolean; onOpen: (open: boolean) => void }) => (
    <AgentModelPicker
      combined
      class={view.class}
      open={view.open}
      onOpenChange={view.onOpen}
      agents={selectableAgents()}
      providers={props.state.providers}
      limits={props.state.limits}
      machines={props.state.machines}
      nodeResourceId={props.state.nodeResourceId}
      nodeName={props.state.nodeName}
      agent={agent()?.id ?? ""}
      choice={effectiveChoices()}
      onAgentChange={(id) => {
        pick({ agent: id });
      }}
      onChoiceChange={(next) => pick({ ...picked(), agent: choices().agent, ...next })}
      onManageProviders={props.onManageProviders}
      disabled={fixed()}
    />
  );
  const measureTools = !phone && props.places !== undefined;
  const permissionItem = (): DraftPlace => ({
    id: "permissions",
    icon: "Shield01",
    label: "Permissions",
    value:
      agent()?.permissions.find((item) => item.id === choices().permission)?.label ||
      choices().permission ||
      t("defaultPermission.choose"),
    onPress: () => permissionOpen.set(true),
    disabled: fixed(),
  });
  const Permissions = () => (
    <WorkspaceChoice
      class={
        phone || !agent()?.permissions.length ? "hidden" : measureTools ? "max-w-24" : undefined
      }
      open={permissionOpen()}
      onOpenChange={({ open: next }) => permissionOpen.set(next)}
      title="Permissions"
      chevron={false}
      value={choices().permission || null}
      items={(agent()?.permissions ?? []).map((item) => ({
        value: item.id,
        icon: "Shield01" as const,
        label: item.label || item.id,
      }))}
      onValueChange={(permission) => pick({ ...picked(), agent: choices().agent, permission })}
      disabled={fixed()}
    />
  );
  const Options = () =>
    measureTools ? (
      <>
        <ComposerTools>{props.tools}</ComposerTools>
        <ComposerPinned>
          <Model class="min-w-0 shrink" open={modelOpen()} onOpen={modelOpen.set} />
        </ComposerPinned>
        <ComposerTools>
          <If when={agent()?.permissions.length}>
            <Permissions />
          </If>
        </ComposerTools>
      </>
    ) : (
      <>
        {props.tools}
        <Model class={phone ? "hidden" : undefined} open={modelOpen()} onOpen={modelOpen.set} />
        <Permissions />
      </>
    );
  return (
    <View>
      <If when={phone}>
        <AsideKeyboard>
          <Options />
        </AsideKeyboard>
      </If>
      <View class="gap-3">
        <If when={measureTools && agent()?.id === "agy-acp"}>
          <Text size="sm" tone="muted" class="px-4">
            {sharedText("draft.antigravityAcp")}
          </Text>
        </If>
        <UploadLine line={uploading} />
        <NewConversationComposer
          scopeKey={String(draft.recovery())}
          maxFiles={MAX_FILES}
          attachLabel="Attach files"
          voiceInput={voice}
          toolItems={[
            ...(props.places ?? []).map((place) => ({
              ...place,
              disabled: place.disabled || unsettled(),
            })),
            {
              id: "model",
              icon: "AiBrain01",
              label: "Model",
              // As the picker beside it says it, or the sheet lists that too.
              value: choiceDisplayLabel(
                agent(),
                props.state.providers,
                effectiveChoices(),
                t("model.default"),
                t("account.defaultShort"),
              ),
              onPress: () => modelOpen.set(true),
              disabled: fixed(),
            },
            ...(measureTools && !agent()?.permissions.length ? [] : [permissionItem()]),
          ]}
          measureTools={measureTools}
          tools={phone ? undefined : <Options />}
          pinned={
            phone
              ? () => (
                  // Without a class it is as wide as its words, under what is after it.
                  <Model class="min-w-0 shrink" open={pinnedOpen()} onOpen={pinnedOpen.set} />
                )
              : undefined
          }
          enterSends={enterSends()}
          value={value()}
          onValueChange={(next) => {
            files.sync(next);
            value.set(next);
            unattached.set("");
          }}
          status="ready"
          // The draft is local. Only submission needs a confirmed destination.
          submitDisabled={
            blocked() ||
            !!waiting() ||
            (!created() &&
              (preferencesStatus() !== "ready" ||
                !agent() ||
                ownBlocked() ||
                !!accountIssue() ||
                !!permissionIssue()))
          }
          error={error() || unattached() || left()}
          onErrorDismiss={() => {
            error.set("");
            unattached.set("");
            left.set("");
          }}
          onSubmit={(next, options) => void send(next, options.talk)}
          attachDisabled={attaching()}
          onAttach={(input) => {
            if (attaching()) return;
            error.set("");
            unattached.set("");
            // A late checkout can change the destination while the file panel
            // is open. Its selection belongs to the draft, as the text does.
            const origin = start();
            const network = props.state.networkId;
            const current = () =>
              !disposed && start() === origin && network === props.client.snapshot.networkId;
            attaching.set(true);
            void pickComposerFiles(input, OWN_FILES, files.held().values())
              .then((picked) => {
                if (!current()) return;
                if (picked.files.length) value.set(files.add(value(), picked.files));
                unattached.set(picked.error);
              })
              .catch((cause) => {
                if (current()) unattached.set(fileError(cause));
              })
              .finally(() => {
                if (current()) attaching.set(false);
              });
          }}
        />
        <If
          when={
            created() || reason() || agentFallback() || creation().command?.phase === "uncertain"
          }
        >
          <AsideKeyboard class="gap-3">
            <If when={agentFallback()}>
              <Text testID="draft-agent-fallback" size="xs" tone="muted" class="px-4">
                {agentFallback()}
              </Text>
            </If>
            <If when={created()}>
              <Text testID="made-place" size="sm" tone="muted" class="px-4">
                {goesTo()}
              </Text>
            </If>
            <If
              when={reason() && !((modelOpen() || pinnedOpen()) && accountIssue() === "signedOut")}
            >
              <Text testID="send-blocked" size="sm" tone="muted" class="px-4">
                {reason()}
              </Text>
            </If>
            <If when={!created() && preferencesStatus() === "error"}>
              <Button variant="outline" onPress={() => void reloadPreferences()}>
                {t("dialog.retry")}
              </Button>
            </If>
            <If when={creation().command?.phase === "uncertain"}>
              <Button
                disabled={!props.state.connected || busy()}
                onPress={() => void checkCreation()}
              >
                Check creation outcome
              </Button>
            </If>
          </AsideKeyboard>
        </If>
      </View>
    </View>
  );
}
