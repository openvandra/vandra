import { Uncertain } from "@openvandra/keywire/state";
import {
  effectiveRouter,
  PermissionRisk,
  SentMessage_State,
  SessionState,
  uriNodeId,
  usageId,
} from "@vandra/app";
import {
  AgentAppDock,
  Alert,
  AlertAction,
  AlertDescription,
  Button,
  type ComposerPart,
  ComposerQueue,
  type ComposerRef,
  ComposerTakeover,
  Icon,
  Text,
  UsageMeterBreakdown,
  UsageMeterGraphic,
} from "agentui/native";
import { cleanup, computed, effect, platform, signal, View } from "nsh";
import { Button as BaseButton } from "nsh/base";
import { compactAction } from "../../web/src/sessions/compact.ts";
import { tightestWindow } from "../../web/src/sessions/planLimits.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import type { PcmCapture } from "./client/dictation.ts";
import { type EditPoint, editablePoints, editRewound } from "./client/edit.ts";
import { type Attached, MAX_FILES, OWN_FILES } from "./client/files.ts";
import { ownModelUnavailable } from "./client/own-model.ts";
import { runningSince } from "./client/session-actions.ts";
import { nameTurnVia } from "./client/turn-via.ts";
import { ComposerFiles } from "./composer-files.ts";
import { composerMessage, composerSuggestions } from "./composer-suggestions.ts";
import { conversationOps } from "./conversation-ops.ts";
import { dictation } from "./dictation.ts";
import { draftBox, recoverDraft } from "./draft-box.ts";
import { appendDraftParts } from "./draft-parts.ts";
import { type LocalSend, localSendsFor } from "./local-sends.ts";
import { askForNotices, openMade } from "./notifications.ts";
import { PermissionRequest } from "./PermissionRequest.tsx";
import { type FileInput, fileError, pickComposerFiles } from "./pick-composer-files.ts";
import { enterSends } from "./preferences.ts";
import { QuestionRequest } from "./QuestionRequest.tsx";
import { SessionRecovery } from "./SessionRecovery.tsx";
import { StartMention } from "./StartMention.tsx";
import { saveFile } from "./save-file.ts";
import { restoredFiles, sentMedia } from "./sent-media.ts";
import { UploadLine } from "./UploadLine.tsx";
import { AsideKeyboard } from "./views/AsideKeyboard.tsx";
import { catalogModelName, effortOptions, pickerLimits } from "./views/agentModels.ts";
import { sharedText, t } from "./views/messages.ts";
import { NewConversationComposer } from "./views/NewConversationComposer.tsx";
import type { QuestionResponse } from "./views/questionAnswers.ts";
import { type PendingMessageRow, SessionView } from "./views/SessionView.tsx";
import { previewSource } from "./views/transcriptMedia.ts";
import { VandraModelPicker } from "./views/VandraModelPicker.tsx";
import { WorkspaceChoice } from "./views/WorkspaceChoice.tsx";

export function Conversation(props: {
  client: NativeClient;
  capture?: PcmCapture;
  snapshot: Snapshot;
  onAnswerQuestions?: (id: string, answers: QuestionResponse[]) => Promise<void>;
  /** Goes to where models and providers are managed. */
  onManageProviders?: () => void;
}) {
  const removeQueued = async (
    ids: string[],
    originNode = props.snapshot.nodeId,
    originSession = props.snapshot.selected,
  ) => {
    for (const id of ids) {
      if (
        disposed ||
        props.client.snapshot.nodeId !== originNode ||
        props.client.snapshot.selected !== originSession
      )
        return;
      await props.client.unqueue(BigInt(id), false, originNode, originSession);
    }
  };
  let composerActions: ComposerRef | undefined;
  const voice = dictation(props.client, props.capture);
  const startOpen = signal(false);
  const routerOpen = signal(false);
  const effortOpen = signal(false);
  const contextOpen = signal(false);
  const suggestions = composerSuggestions(
    props.client,
    () => props.snapshot,
    () => startOpen.set(true),
  );
  const files = new ComposerFiles();
  const editing = signal<
    | {
        key: string;
        owns: () => boolean;
        point: EditPoint;
        phase: "ready" | "refused" | "rewound" | "uncertain";
      }
    | undefined
  >(undefined);
  const draft = draftBox({
    drafts: props.client.drafts,
    files,
    network: () => props.snapshot.networkId,
    key: () => `${props.snapshot.nodeId}/${props.snapshot.selected}`,
  });
  const localSends = localSendsFor(props.client);
  // The editor never owns the underlying draft. A put-back, even during
  // another edit, goes to that draft and survives Cancel edit.
  const edited = signal<ComposerPart[]>([]);
  const value = () => (editing() ? edited() : draft.value());
  const setValue = (next: ComposerPart[]) => (editing() ? edited : draft.value).set(next);
  const editable = computed(() => editablePoints(props.snapshot));
  const beginEdit = (id: string) => {
    if (attaching() || editingBusy() || editing()?.phase === "uncertain") return;
    const point = editable().get(id);
    if (!point) return;
    if (editing()) leaveEdit();
    edited.set([{ text: point.text }]);
    editing.set({
      key: currentScope(),
      owns: localSends.ownership(props.snapshot.networkId, props.snapshot.nodeId),
      point,
      phase: "ready",
    });
    error.set("");
  };
  effect(() => {
    const held = editing();
    if (held?.phase === "uncertain" && editRewound(held.point, props.snapshot.turnRecords)) {
      editing.set({ ...held, phase: "rewound" });
      error.set("The Node confirmed the rewind. Send your edited message when ready.");
    }
  });
  let disposed = false;
  const currentScope = () =>
    `${props.snapshot.networkId}/${props.snapshot.nodeId}/${props.snapshot.selected}`;
  const ops = conversationOps(currentScope, () => disposed);
  const { error, unattached, compacting, uploading } = ops;
  let routerScope = currentScope();
  let attachmentEpoch = 0;
  let editAttempt:
    | {
        controller: AbortController;
        spoken?: ComposerPart[];
        submitted?: ComposerPart[];
        newer?: boolean;
      }
    | undefined;
  const leaveEdit = (discard = false) => {
    const held = editing();
    const attempt = editAttempt;
    editAttempt = undefined;
    attempt?.controller.abort();
    if (held?.owns() && !discard) {
      // Once handed to the local queue the submitted version is already
      // retained by ID. Only unsent edits belong in the draft here.
      if (!attempt?.submitted) {
        recoverDraft(
          props.client.drafts,
          held.key,
          appendDraftParts(attempt?.spoken ?? [], edited()),
        );
      } else if (edited() !== attempt.submitted) {
        attempt.newer = true;
        recoverDraft(props.client.drafts, held.key, edited());
      }
    }
    editingBusy.set(false);
    editing.set(undefined);
    edited.set([]);
  };
  effect(() => {
    const next = currentScope();
    if (next === routerScope) return;
    const previous = routerScope;
    routerScope = next;
    // Returning to the same conversation must not revive a previous read.
    attachmentEpoch++;
    ops.clearTransient(previous);
    ops.clearTransient(next);
    routerOpen.set(false);
    effortOpen.set(false);
    modelOpen.set(false);
    permissionOpen.set(false);
    startOpen.set(false);
    contextOpen.set(false);
    attaching.set(false);
    leaveEdit();
    voice?.onCancel();
  });
  effect(() => {
    props.client.wantWrites("router", routerOpen());
  });
  cleanup(() => {
    disposed = true;
    leaveEdit();
    props.client.wantWrites("router", false);
    files.clear();
  });
  const attaching = signal(false);
  const editingBusy = signal(false);
  const pendingOps = signal<ReadonlySet<string>>(new Set());
  const operationKey = (name: string) => JSON.stringify([currentScope(), name]);
  const opBusy = (name: string) => pendingOps().has(operationKey(name));
  const modelOpen = signal(false);
  const permissionOpen = signal(false);
  // Read in many places, of lists with thousands of entries.
  const session = computed(() => {
    const list = props.snapshot.sessions;
    const id = props.snapshot.selected;
    if (!id) return undefined;
    const node = props.client.network?.node(props.snapshot.nodeId);
    return node ? node.sessions.get(id) : list.find((s) => s.id === id);
  });
  const usage = computed(() => {
    const list = props.snapshot.usage;
    const { agent, native } = session() ?? {};
    if (agent === undefined || native === undefined) return undefined;
    const col = props.client.network?.node(props.snapshot.nodeId)?.activeCollections?.usage;
    return col && agent && native
      ? col.get(usageId(agent, native))
      : list.find((u) => u.agent === agent && u.native === native);
  });
  const agent = () => props.snapshot.agents.find((a) => a.id === session()?.agent);
  const ownBlocked = () => ownModelUnavailable(agent(), session()?.provider ?? "", session());
  const chosen = computed(() => ({
    provider: session()?.provider ?? "",
    model: session()?.model ?? "",
    effort: session()?.effort ?? "",
  }));
  const sameScope = (originNetwork: string, originNode: string, originSession: string) =>
    !disposed &&
    props.client.snapshot.networkId === originNetwork &&
    props.client.snapshot.nodeId === originNode &&
    props.client.snapshot.selected === originSession;
  // Per-action change runner for non-send controls (model, permission, router, fork)
  // so they never share or lock the composer's send pending state.
  const change = async (opKey: string, action: () => Promise<void>) => {
    if (opBusy(opKey)) return;
    const epoch = attachmentEpoch;
    const originNetwork = props.snapshot.networkId;
    const originNode = props.snapshot.nodeId;
    const originSession = props.snapshot.selected;
    const next = new Set(pendingOps());
    const key = operationKey(opKey);
    next.add(key);
    pendingOps.set(next);
    error.set("");
    try {
      await action();
    } catch (cause) {
      if (epoch === attachmentEpoch && sameScope(originNetwork, originNode, originSession))
        error.set(
          cause instanceof Uncertain
            ? `${t("devices.uncertain")}. ${cause.message}`
            : String(cause),
        );
    } finally {
      if (!disposed) {
        const after = new Set(pendingOps());
        after.delete(key);
        pendingOps.set(after);
      }
    }
  };
  const running = () =>
    session()?.state === SessionState.RUNNING || session()?.state === SessionState.CANCELLING;
  const requests = computed(() =>
    props.snapshot.requests.filter((r) => r.sessionId === props.snapshot.selected && !r.answer),
  );
  const forkableIds = computed(() =>
    props.snapshot.connected && agent()?.fork
      ? props.snapshot.items
          .filter((item) => item.kind.case === "agent" && props.snapshot.itemOffsets.has(item.id))
          .map((item) => item.id)
      : [],
  );
  const requestAside = signal(false);
  let requestId: string | undefined;
  effect(() => {
    const next = requests()[0]?.id;
    if (next !== requestId) requestAside.set(false);
    requestId = next;
  });
  const sends = sentMedia(localSends, () => props.snapshot);
  const media = (blob: string) => previewSource(props.snapshot.media[blob], sends().sources[blob]);
  const loadMedia = (blob: string) => {
    void props.client.loadImage(blob, props.snapshot.media);
  };
  const older = () => {
    const originScope = currentScope();
    return props.client.loadEarlier().catch((cause) => {
      ops.setErrorFor(originScope, String(cause));
      return false;
    });
  };
  const pick = async (images: FileInput) => {
    if (attaching() || editing()) return;
    attaching.set(true);
    error.set("");
    unattached.set("");
    const originNetwork = props.snapshot.networkId;
    const originNode = props.snapshot.nodeId;
    const selected = props.snapshot.selected;
    const epoch = attachmentEpoch;
    const current = () =>
      epoch === attachmentEpoch && sameScope(originNetwork, originNode, selected);
    try {
      const picked = await pickComposerFiles(images, OWN_FILES, files.held().values());
      if (!current()) return;
      if (picked.files.length) setValue(files.add(value(), picked.files));
      unattached.set(picked.error);
    } catch (cause) {
      if (current()) unattached.set(fileError(cause));
    } finally {
      if (current()) attaching.set(false);
    }
  };
  const download = (file: { blob: string }) => {
    const originNode = props.snapshot.nodeId;
    const epoch = attachmentEpoch;
    const current = () => !disposed && epoch === attachmentEpoch;
    void props.client
      .downloadFile(file.blob, originNode)
      .then((download) => saveFile(download, current))
      .catch((cause) => {
        if (current()) error.set(String(cause));
      });
  };
  const putBackIntoDraft = (parts: ComposerPart[], attachments: ReadonlyMap<string, Attached>) => {
    recoverDraft(props.client.drafts, currentScope(), parts, attachments);
  };
  const send = async (next: ComposerPart[], steer = false, talk = false) => {
    const held = editing();
    const editValue = edited();
    const keepTalk = () => {
      if (talk && !disposed) setValue(appendDraftParts(next, value()));
    };
    if (ownBlocked() || (held && (editingBusy() || held.phase === "uncertain"))) {
      keepTalk();
      return;
    }
    const originNetwork = props.snapshot.networkId;
    const originNode = props.snapshot.nodeId;
    const originSession = props.snapshot.selected;
    const originKey = `${originNetwork}/${originNode}/${originSession}`;
    let sendFiles: ReturnType<typeof files.files>;
    try {
      // Words talked are sent alone; the draft and its attachments stay in the box.
      sendFiles = talk ? [] : files.files(next);
    } catch (cause) {
      keepTalk();
      if (!disposed) error.set(String(cause));
      return;
    }
    const heldAttachments = talk ? new Map() : new Map(files.held());
    const text = composerMessage(next.filter((part) => !part.attachment));
    error.set("");
    unattached.set("");

    const enqueue = {
      network: originNetwork,
      node: originNode,
      session: originSession,
      parts: next,
      text,
      files: sendFiles,
      attachments: heldAttachments,
      steer,
      talk,
      send: (entry: LocalSend, owns: () => boolean) => {
        const { upload, done } = uploading.start(entry.files, originKey);
        return props.client
          .sendTo(
            entry.session,
            entry.text,
            entry.files,
            entry.steer,
            entry.node,
            upload,
            entry.id,
            owns,
          )
          .finally(done);
      },
    };

    if (!held) {
      if (!talk) {
        files.clear();
        setValue([]);
        props.client.drafts.keep(originKey, [], new Map());
        void props.client.drafts.flush();
      }
      localSends.enqueue({
        ...enqueue,
        onSent: () => askForNotices(),
        onFailed: talk
          ? (_entry, cause) => {
              recoverDraft(props.client.drafts, originKey, next);
              if (sameScope(originNetwork, originNode, originSession)) error.set(String(cause));
            }
          : undefined,
      });
      return;
    }

    // A cancelled rewind can still have reached the Node. It must never
    // trigger the follow-up send, even after switching away and back.
    const attempt: NonNullable<typeof editAttempt> = {
      controller: new AbortController(),
      spoken: talk ? next : undefined,
    };
    editAttempt = attempt;
    const current = () =>
      editAttempt === attempt && held.owns() && sameScope(originNetwork, originNode, originSession);
    editingBusy.set(true);
    if (held.phase === "ready" || held.phase === "refused") {
      try {
        await props.client.rewindForEdit(
          held.point.item,
          originNode,
          originSession,
          attempt.controller.signal,
        );
      } catch (cause) {
        if (current()) {
          editing.set({ ...held, phase: cause instanceof Uncertain ? "uncertain" : "refused" });
          keepTalk();
          error.set(String(cause));
          editAttempt = undefined;
          editingBusy.set(false);
        }
        return;
      }
      if (!current()) return;
      editing.set({ ...held, phase: "rewound" });
    }
    if (!current()) return;
    attempt.submitted = editValue;
    localSends.enqueue({
      ...enqueue,
      onSent: () => {
        askForNotices();
        if (current()) leaveEdit();
      },
      onUncertain: () => {
        if (current()) leaveEdit();
      },
      onFailed: (_entry, cause) => {
        if (current()) {
          keepTalk();
          error.set(String(cause));
          editAttempt = undefined;
          editingBusy.set(false);
          return;
        }
        // A definite pre-outbox failure. A newer edit already saved on
        // departure supersedes the typed version, but not a voice message.
        const restore = talk
          ? appendDraftParts(next, attempt.newer ? [] : editValue)
          : attempt.newer
            ? []
            : next;
        recoverDraft(props.client.drafts, originKey, restore, heldAttachments);
      },
    });
  };
  const planWindow = () =>
    tightestWindow(
      pickerLimits(
        props.snapshot.limits ?? new Map(),
        { provider: session()?.provider ?? "", agent: session()?.agent ?? "" },
        props.snapshot.providers,
      ),
    );
  const effortItems = () =>
    effortOptions(agent(), props.snapshot.providers, chosen(), t("model.default"));
  const Options = () => (
    <View class="flex-row items-center gap-2">
      <WorkspaceChoice
        class="hidden"
        title="Bridge router"
        open={routerOpen()}
        onOpenChange={({ open: next }) => routerOpen.set(next)}
        value={session()?.router || "follow"}
        items={[
          {
            value: "follow",
            label:
              props.snapshot.writes === undefined ||
              props.client.writesFor(["router.save"]) !== "allowed"
                ? "Network default"
                : `Network default · ${effectiveRouter(
                    props.snapshot.routerSettings,
                    props.snapshot.nodeResourceId ? uriNodeId(props.snapshot.nodeResourceId) : "",
                  )}`,
          },
          { value: "manual", label: "Manual", description: "Follows the model picker" },
          ...(props.snapshot.routers ?? []).map((router) => ({
            value: router.id,
            label: router.capabilities.includes("content")
              ? `${router.name} · Reads turn content`
              : router.name,
          })),
        ]}
        onValueChange={(value) =>
          void change("router", () => props.client.setRouter(value === "follow" ? "" : value))
        }
      />
      <WorkspaceChoice
        class="hidden"
        title="Effort"
        open={effortOpen()}
        onOpenChange={({ open: next }) => effortOpen.set(next)}
        value={session()?.effort}
        items={effortItems()}
        onValueChange={(effort) =>
          void change("effort", () =>
            props.client.setModel({
              provider: session()?.provider ?? "",
              model: session()?.model ?? "",
              effort,
            }),
          )
        }
      />
      <VandraModelPicker
        class={platform.idiom === "phone" ? "hidden" : undefined}
        combined
        open={modelOpen()}
        onOpenChange={modelOpen.set}
        agent={agent()}
        providers={props.snapshot.providers}
        limits={props.snapshot.limits}
        machines={props.snapshot.machines}
        nodeResourceId={props.snapshot.nodeResourceId}
        nodeName={props.snapshot.nodeName}
        value={chosen()}
        disabled={opBusy("model") || !props.snapshot.connected}
        onValueChange={(choice) => void change("model", () => props.client.setModel(choice))}
        onManage={props.onManageProviders}
      />
      <If when={agent()?.permissions.length}>
        <WorkspaceChoice
          class={platform.idiom === "phone" ? "hidden" : undefined}
          open={permissionOpen()}
          onOpenChange={({ open: next }) => permissionOpen.set(next)}
          title="Permissions"
          chevron={false}
          items={
            agent()?.permissions.map((p) => ({
              value: p.id,
              icon: "Shield01" as const,
              label: p.label || p.id,
              description: p.description,
              tone: p.risk === PermissionRisk.FULL ? ("destructive" as const) : undefined,
            })) ?? []
          }
          value={session()?.permission || agent()?.permissions[0]?.id}
          disabled={opBusy("permission") || !props.snapshot.connected}
          onValueChange={(level) =>
            void change("permission", () => props.client.setPermission(level))
          }
        />
      </If>
    </View>
  );
  const compactCount = (value: bigint) =>
    new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 }).format(
      Number(value),
    );
  const compact = () =>
    session() ? compactAction(session()!, agent()) : { visible: false, enabled: false };
  const actionPhase = (op: "compact" | "unqueue" | "edit-queued" | "reorder" | "rewind") => {
    const byOp = props.snapshot.sessionCommandActions?.get(props.snapshot.selected)?.get(op);
    if (byOp) return byOp.phase;
    const collapsed = props.snapshot.sessionCommands.get(props.snapshot.selected);
    return collapsed?.operation === op ? collapsed.phase : undefined;
  };
  const compactBusy = () => ["pending", "uncertain"].includes(actionPhase("compact") ?? "");
  const queueBusy = () =>
    (["unqueue", "edit-queued", "reorder"] as const).some((op) =>
      ["pending", "uncertain"].includes(actionPhase(op) ?? ""),
    );
  const compactDisabled = () =>
    !compact().enabled || !props.snapshot.connected || compacting() || compactBusy();
  const compactSession = async () => {
    if (compactDisabled()) return;
    const originNode = props.snapshot.nodeId;
    const originSession = props.snapshot.selected;
    if (!originSession) return;
    const token = ops.beginCompact();
    try {
      await props.client.compact(originSession, originNode);
    } catch (cause) {
      const message = cause instanceof Error ? cause.message : String(cause);
      ops.setErrorFor(
        token.scope,
        cause instanceof Uncertain
          ? `${t("devices.uncertain")}. ${message}`
          : sharedText("command.rejected").replace("{message}", message),
      );
    } finally {
      ops.endCompact(token);
    }
  };
  const Context = () => (
    <If when={usage()?.models.length}>
      <UsageMeterBreakdown
        label="Context"
        open={contextOpen()}
        onOpenChange={({ open }) => contextOpen.set(open)}
        graphicClass={platform.idiom === "phone" ? "size-5" : undefined}
        // The words beside the ring need a button wider than an icon's.
        hasChildren
        value={
          usage()!.window > 0n ? (Number(usage()!.context) / Number(usage()!.window)) * 100 : 0
        }
        valueText={
          usage()!.window > 0n
            ? `${usage()!.context} of ${usage()!.window} tokens`
            : "Context size unavailable"
        }
        actions={
          compact().visible
            ? [
                {
                  key: "compact",
                  label: sharedText("usage.compact"),
                  shortcut: "/compact",
                  disabled: compactDisabled(),
                },
              ]
            : []
        }
        onAction={({ index }) => {
          if (index !== 0) return;
          contextOpen.set(false);
          void compactSession();
        }}
      >
        <If
          when={platform.idiom === "phone"}
          else={
            <Text size="2sm">
              {usage()!.window > 0n
                ? usage()!.context > 0n && usage()!.context * 100n < usage()!.window
                  ? "<1%"
                  : `${Math.round((Number(usage()!.context) / Number(usage()!.window)) * 100)}%`
                : "–"}
            </Text>
          }
        >
          {/* As the sheet's other rows: label, value and chevron. */}
          <View class="ms-1 flex-1 flex-row items-center gap-1">
            <Text size="md" class="flex-1">
              Context
            </Text>
            <Text size="sm" tone="muted">
              {`${compactCount(usage()!.context)} of ${compactCount(usage()!.window)}`}
            </Text>
            <Icon name="ArrowRight01" size="sm" tone="muted" />
          </View>
        </If>
      </UsageMeterBreakdown>
    </If>
  );
  const pendingMessages = computed((): PendingMessageRow[] => {
    const originScope = currentScope();
    const { outbox, pending, originals, previews, queued, mine } = sends();
    const outboxRows: PendingMessageRow[] = outbox.map((m) => {
      const original = originals.get(m.sentId ?? "");
      const dismiss = () => {
        void props.client
          .dismissMessage(m.id)
          ?.then(() => {
            if (original) localSends.forget(original.id);
          })
          .catch((cause) => ops.setErrorFor(originScope, String(cause)));
      };
      const sending = m.status === "pending" || m.status === "accepted";
      const uncertain = m.status === "uncertain" || m.status === "stale";
      return {
        key: m.sentId || `outbox:${m.id}`,
        text: m.text,
        attachments: previews.get(m.sentId ?? "") ?? restoredFiles(m.attachments),
        status: sending ? "sending" : uncertain ? "uncertain" : "failed",
        statusLabel:
          m.status === "accepted"
            ? "Accepted by Node; waiting for its recorded outcome."
            : m.status === "pending"
              ? sharedText("unsent.sending")
              : sharedText("unsent.title"),
        detail: sending ? undefined : m.error || "This saved message needs your review.",
        note: sending
          ? undefined
          : "Dismissing does not cancel a message the Node may have received.",
        onCheck: uncertain
          ? () => {
              void props.client
                .checkMessage(m.id)
                ?.catch((cause) => ops.setErrorFor(originScope, String(cause)));
            }
          : undefined,
        onPutBack:
          !sending && (!!original || !m.attachments?.length)
            ? () => {
                dismiss();
                if (original) putBackIntoDraft(original.parts, original.attachments);
                else putBackIntoDraft([{ text: m.text }], new Map());
              }
            : undefined,
        onDismiss: dismiss,
      };
    });

    const localRows: PendingMessageRow[] = pending.map((entry) => {
      const attachments = previews.get(entry.id) ?? [];
      // Keep full-size pictures here. The queue shelf owns the editable text and controls.
      if (queued.has(entry.id))
        return {
          key: entry.id,
          text: "",
          attachments,
          status: "sending",
          statusLabel: sharedText("queue.justQueued"),
        };
      if (mine.get(entry.id) === SentMessage_State.UNCONFIRMED)
        return {
          key: entry.id,
          text: entry.text,
          attachments,
          status: "uncertain",
          statusLabel: "Delivery unconfirmed. Check the conversation before sending again.",
        };
      return {
        key: entry.id,
        text: entry.text,
        attachments,
        status: entry.status,
        statusLabel:
          entry.status === "sending" ? sharedText("unsent.sending") : sharedText("unsent.title"),
        detail: entry.status === "sending" ? undefined : entry.error,
        note:
          entry.status === "uncertain"
            ? "Dismissing does not cancel a message the Node may have received."
            : undefined,
        onRetry: entry.status === "failed" ? () => localSends.retry(entry.id) : undefined,
        onPutBack:
          entry.status !== "sending"
            ? () => {
                const taken = localSends.takeBack(entry.id);
                if (taken) putBackIntoDraft(taken.parts, taken.attachments);
              }
            : undefined,
        onDismiss: entry.status !== "sending" ? () => localSends.dismiss(entry.id) : undefined,
      };
    });

    return [...outboxRows, ...localRows];
  });
  return (
    <View class="flex-1 min-h-0">
      <StartMention
        state={props.snapshot}
        open={startOpen()}
        onOpenChange={startOpen.set}
        onPick={(mention) => composerActions?.insert([{ mention }, { text: " " }])}
      />
      <SessionView
        session={session()}
        sessionKey={currentScope()}
        savedScrollPosition={props.snapshot.scrollPosition}
        onScrollPositionChange={(pos) =>
          props.client.setScrollPosition(props.snapshot.nodeId, props.snapshot.selected, pos)
        }
        transcriptBase={props.snapshot.transcriptBase}
        items={props.snapshot.items}
        sender={props.snapshot.ownKey}
        pendingMessages={pendingMessages()}
        liveIds={props.snapshot.liveIds}
        catchingUp={props.snapshot.catchingUp}
        attachments={{ ...sends().extra, ...props.snapshot.attachments }}
        media={media}
        onNearMedia={(blobs, watcher, visible, recover) =>
          props.client.nearImages(blobs, watcher, visible, props.snapshot.media, recover)
        }
        onLoadMedia={loadMedia}
        onDownloadFile={download}
        requests={requests()}
        running={running()}
        runningSince={runningSince(session(), props.snapshot.turnRecords)}
        connected={props.snapshot.connected}
        moreHistory={props.snapshot.moreHistory}
        loadingHistory={props.snapshot.loadingHistory}
        historyLimited={props.snapshot.historyLimited}
        onLoadEarlier={older}
        editableIds={[...editable().keys()]}
        turnRecords={props.snapshot.turnRecords}
        turnsReady={props.snapshot.turnsReady}
        itemOffsets={props.snapshot.itemOffsets}
        transcriptEpoch={props.snapshot.transcriptEpoch}
        modelName={(id) => catalogModelName(agent(), id)}
        nameVia={(via) => nameTurnVia(via, session()?.agent ?? "", props.snapshot)}
        forkableIds={forkableIds()}
        forkBusy={(id) => opBusy(`fork:${id}`)}
        onFork={(id) => {
          const originNode = props.snapshot.nodeId;
          const epoch = attachmentEpoch;
          void change(`fork:${id}`, () =>
            openMade(props.client.fork(id, originNode), (made) => {
              if (
                !disposed &&
                epoch === attachmentEpoch &&
                props.client.snapshot.nodeId === originNode
              )
                props.client.open(made);
            }),
          );
        }}
        onEdit={beginEdit}
      />
      <AgentAppDock>
        <View class="min-w-0">
          <AsideKeyboard>
            <SessionRecovery client={props.client} snapshot={props.snapshot} />

            <If when={editing()}>
              <View class="flex-row items-center gap-2 pb-2">
                <Text size="sm" tone="muted">
                  {editing()?.phase === "uncertain"
                    ? "Rewind outcome unconfirmed. Check again or cancel edit."
                    : "Editing a sent message"}
                </Text>
                <If when={editing()?.phase === "uncertain"}>
                  <Button
                    testID="edit-check-rewind"
                    variant="outline"
                    disabled={!props.snapshot.connected}
                    onPress={() => {
                      const original = editing();
                      void props.client
                        .checkSessionCommand(props.snapshot.selected, "rewind")
                        .then(() => {
                          if (disposed || original !== editing()) return;
                          const phase = actionPhase("rewind");
                          const held = editing();
                          if (held && phase === "accepted") {
                            editing.set({ ...held, phase: "rewound" });
                            error.set(
                              "The Node confirmed the rewind. Send your edited message when ready.",
                            );
                          } else if (held && phase === "rejected") {
                            editing.set({ ...held, phase: "refused" });
                          }
                        })
                        .catch((cause) => {
                          if (!disposed && original === editing()) error.set(String(cause));
                        });
                    }}
                  >
                    {t("devices.checkAgain")}
                  </Button>
                </If>
                <Button
                  testID="edit-cancel"
                  variant="ghost"
                  onPress={() => {
                    if (editing()?.phase === "uncertain") {
                      props.client.abandonSessionCommand(props.snapshot.selected, "rewind");
                    }
                    const waiting = editingBusy();
                    leaveEdit(!waiting && editing()?.phase === "ready");
                    error.set(
                      waiting
                        ? "Stopped waiting. Check the conversation for changes before sending again."
                        : "",
                    );
                  }}
                >
                  {editingBusy() ? "Stop waiting" : "Cancel edit"}
                </Button>
              </View>
            </If>
          </AsideKeyboard>
          <ComposerTakeover
            requestId={requests()[0]?.id}
            request={
              requests().length ? (
                <>
                  <Each
                    of={requests().slice(0, 1)}
                    key={(r) => `${props.snapshot.nodeId}:${props.snapshot.selected}:${r.id}`}
                  >
                    {(request) => {
                      const originNode = props.snapshot.nodeId;
                      const originSession = props.snapshot.selected;
                      return (
                        <If
                          when={request().kind.case === "questions"}
                          else={
                            <PermissionRequest
                              client={props.client}
                              snapshot={props.snapshot}
                              request={request()}
                              connected={props.snapshot.connected}
                              originNode={originNode}
                              originSession={originSession}
                            />
                          }
                        >
                          <QuestionRequest
                            request={request()}
                            connected={props.snapshot.connected}
                            onAnswer={(id, answers) =>
                              props.client.answerQuestions(id, answers, originNode, originSession)
                            }
                          />
                        </If>
                      );
                    }}
                  </Each>
                  <If when={requests().length > 1}>
                    <Text size="xs" tone="muted">
                      {requests().length - 1} more requests remain.
                    </Text>
                  </If>
                </>
              ) : undefined
            }
            status={
              requests()[0]?.kind.case === "questions"
                ? "Questions for you"
                : requests()[0]?.kind.case === "secret"
                  ? "Needs something only you have"
                  : "Needs your approval"
            }
            aside={requestAside()}
            canSetAside={requests()[0]?.kind.case === "questions"}
            stoppable={props.snapshot.connected && running()}
            onAsideChange={({ aside }) => requestAside.set(aside)}
            onStop={
              props.snapshot.connected && running()
                ? () => {
                    const originScope = currentScope();
                    void props.client
                      .stop()
                      .catch((cause) => ops.setErrorFor(originScope, String(cause)));
                  }
                : undefined
            }
          >
            <AsideKeyboard>
              <If when={ownBlocked()}>
                <Alert variant="warning">
                  <AlertDescription>{sharedText("session.ownModelOff")}</AlertDescription>
                  <AlertAction>
                    <Button size="sm" variant="outline" onPress={() => modelOpen.set(true)}>
                      {sharedText("model.chooseAnother")}
                    </Button>
                  </AlertAction>
                </Alert>
              </If>
              <If when={platform.idiom === "phone"}>
                <Options />
              </If>
            </AsideKeyboard>
            <If when={!session()?.elsewhere}>
              <Each
                of={
                  sends().entries.length
                    ? [{ node: props.snapshot.nodeId, session: props.snapshot.selected }]
                    : []
                }
                key={(scope) => `${scope.node}:${scope.session}`}
              >
                {(scope) => {
                  const originNode = scope().node;
                  const originSession = scope().session;
                  const originScope = `${props.snapshot.networkId}/${originNode}/${originSession}`;
                  return (
                    <ComposerQueue
                      items={sends().entries.map((entry) => ({
                        id: String(entry.id),
                        text: entry.command ? "Compact conversation" : entry.text,
                        editable: !entry.command,
                        attachments:
                          entry.sender === props.snapshot.ownKey &&
                          sends().previews.has(entry.sentId)
                            ? []
                            : entry.attachments.map((file, index) => ({
                                id: String(index),
                                name: file.name,
                                kind: file.mediaType.startsWith("image/")
                                  ? ("image" as const)
                                  : ("file" as const),
                              })),
                      }))}
                      paused={!running()}
                      pausedReason="Waiting for you"
                      sending={!props.snapshot.connected || queueBusy()}
                      removable
                      onRemove={({ ids }) => {
                        void removeQueued(ids, originNode, originSession).catch((cause) => {
                          ops.setErrorFor(originScope, String(cause));
                        });
                      }}
                      sendsNow
                      onSendNow={({ id }) => {
                        void props.client
                          .unqueue(BigInt(id), true, originNode, originSession)
                          .catch((cause) => {
                            ops.setErrorFor(originScope, String(cause));
                          });
                      }}
                      savesEdits
                      onSaveEdit={({ id, text }) => {
                        void props.client
                          .editQueued(BigInt(id), text, originNode, originSession)
                          .catch((cause) => {
                            ops.setErrorFor(originScope, String(cause));
                          });
                      }}
                      reorderable
                      onReorder={({ ids }) => {
                        void props.client
                          .reorderQueue(ids.map(BigInt), originNode, originSession)
                          .catch((cause) => {
                            ops.setErrorFor(originScope, String(cause));
                          });
                      }}
                    />
                  );
                }}
              </Each>
              <UploadLine line={uploading} />
              <NewConversationComposer
                scopeKey={`${currentScope()}/${draft.recovery()}`}
                voiceInput={voice}
                actions={(actions) => {
                  composerActions = actions;
                }}
                suggestions={suggestions.items()}
                suggestionStatus={suggestions.status()}
                onSuggestionQueryChange={suggestions.query}
                onSuggestionPathChange={suggestions.path}
                enterSends={enterSends()}
                value={value()}
                onValueChange={(next) => {
                  if (!editing()) files.sync(next);
                  setValue(next);
                  unattached.set("");
                }}
                onAttach={editing() ? undefined : pick}
                maxFiles={MAX_FILES}
                toolItems={[
                  ...((agent()?.providerDialects.length ?? 0) > 0
                    ? [
                        {
                          id: "router",
                          icon: "GitBranch" as const,
                          label: "Bridge router",
                          disabled: !props.snapshot.routers || opBusy("router"),
                          onPress: () => routerOpen.set(true),
                        },
                      ]
                    : []),
                  {
                    id: "model",
                    label: "Model",
                    icon: "AiBrain01",
                    value: session()?.model || "Default",
                    content: (
                      <BaseButton
                        testID="session-option-model"
                        accessibilityLabel="Model"
                        class="h-13 w-full flex-row items-center gap-3 px-4 border-t border-border hover:bg-muted"
                        disabled={opBusy("model") || !props.snapshot.connected}
                        onPress={() => modelOpen.set(true)}
                      >
                        <Icon name="AiChip" size="lg" tone="muted" />
                        <Text size="md" class="flex-1 min-w-0 line-clamp-1">
                          Model
                        </Text>
                        <Text size="sm" tone="muted" class="min-w-0 shrink line-clamp-1">
                          {catalogModelName(agent(), session()?.model ?? "")}
                        </Text>
                        <If when={planWindow()?.usedFraction !== undefined}>
                          <UsageMeterGraphic
                            variant="bar"
                            tone="quiet"
                            value={planWindow()!.usedFraction! * 100}
                          />
                        </If>
                        <Icon name="ArrowRight01" size="sm" tone="muted" />
                      </BaseButton>
                    ),
                    disabled: opBusy("model") || !props.snapshot.connected,
                    onPress: () => modelOpen.set(true),
                  },
                  ...(usage()?.models.length
                    ? [
                        {
                          id: "context",
                          label: "Context",
                          content: (
                            <View class="h-13 px-2 justify-center border-t border-border">
                              <Context />
                            </View>
                          ),
                        },
                      ]
                    : []),
                  ...(agent()?.permissions.length
                    ? [
                        {
                          id: "permissions",
                          label: "Permissions",
                          icon: "Shield01" as const,
                          value:
                            agent()?.permissions.find((item) => item.id === session()?.permission)
                              ?.label || session()?.permission,
                          disabled: opBusy("permission") || !props.snapshot.connected,
                          onPress: () => permissionOpen.set(true),
                        },
                      ]
                    : []),
                  ...(effortItems().length
                    ? [
                        {
                          id: "effort",
                          icon: "AiBrain01" as const,
                          label: "Effort",
                          value:
                            effortItems().find((item) => item.value === session()?.effort)?.label ||
                            session()?.effort,
                          onPress: () => effortOpen.set(true),
                          disabled: opBusy("effort"),
                        },
                      ]
                    : []),
                ]}
                tools={platform.idiom === "phone" ? undefined : <Options />}
                trailing={platform.idiom === "phone" ? undefined : <Context />}
                followUps={!editing()}
                onSubmit={(next, options) =>
                  void send(next, options.followUp === "steer", options.talk)
                }
                disabled={false}
                attachDisabled={attaching()}
                submitDisabled={
                  attaching() || ownBlocked() || editingBusy() || editing()?.phase === "uncertain"
                }
                status={
                  session()?.state === SessionState.CANCELLING
                    ? "stopping"
                    : running()
                      ? "running"
                      : "ready"
                }
                onStop={() => {
                  const originScope = currentScope();
                  void props.client
                    .stop()
                    .catch((cause) => ops.setErrorFor(originScope, String(cause)));
                }}
                error={error() || unattached()}
                onErrorDismiss={() => {
                  error.set("");
                  unattached.set("");
                }}
              />
            </If>
          </ComposerTakeover>
        </View>
      </AgentAppDock>
    </View>
  );
}
