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
import { cleanup, computed, effect, signal, View } from "nsh";
import { Button as BaseButton } from "nsh/base";
import { cardQueue, cardWrites, hasCardReceipt, sendCardReply } from "./a2ui/send.ts";
import { attachmentDownloads } from "./attachment-downloads.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { compactControls } from "./client/device-os.ts";
import type { PcmCapture } from "./client/dictation.ts";
import {
  type EditPoint,
  editablePoints,
  editRewound,
  type FailedMessageAction,
  failedMessageActions,
} from "./client/edit.ts";
import {
  type Attached,
  hasDownloadableBlob,
  MAX_FILES,
  OWN_FILES,
  ownerSessionAttachments,
} from "./client/files.ts";
import {
  canSubmitSessionModelChange,
  isSessionAccountLocked,
  ownModelUnavailable,
  sessionAccountIssue,
} from "./client/own-model.ts";
import { runningSince } from "./client/session-actions.ts";
import { nameTurnVia } from "./client/turn-via.ts";
import { ComposerFiles } from "./composer-files.ts";
import { sameHistory, sentMessageHistory } from "./composer-history.ts";
import {
  composerMessage,
  composerSuggestions,
  sentComposerMessage,
} from "./composer-suggestions.ts";
import { conversationOps } from "./conversation-ops.ts";
import { dictation } from "./dictation.ts";
import { draftBox, recoverDraft } from "./draft-box.ts";
import { appendDraftParts, draftAfterEdit, type EditSend } from "./draft-parts.ts";
import { type LocalSend, localSendsFor } from "./local-sends.ts";
import { askForNotices, openMade } from "./notifications.ts";
import { PermissionRequest } from "./PermissionRequest.tsx";
import { type FileInput, fileError, pickComposerFiles } from "./pick-composer-files.ts";
import { enterSends, followUpBehavior } from "./preferences.ts";
import { QuestionRequest } from "./QuestionRequest.tsx";
import { canEditQueued, editableRefs, queueMessage } from "./queue-message.ts";
import {
  createQueueThumbnails,
  isQueuedImageAttachment,
  type QueueThumbnailBinding,
} from "./queue-thumbnails.ts";
import {
  draftAfterQueuedEdit,
  draftAfterQueuedSave,
  isUnchangedQueuedEdit,
  type QueuedEditAttempt,
  queuedEditParts,
  sameParts,
  shouldReleaseQueuedEdit,
} from "./queued-edit.ts";
import { SessionRecovery } from "./SessionRecovery.tsx";
import { StartMention } from "./StartMention.tsx";
import { restoredFiles, sentMedia } from "./sent-media.ts";
import { compactAction } from "./shared/compact.ts";
import { tightestWindow } from "./shared/planLimits.ts";
import { UploadLine } from "./UploadLine.tsx";
import { AsideKeyboard } from "./views/AsideKeyboard.tsx";
import {
  catalogModelName,
  choiceDisplayLabel,
  effortOptions,
  pickerLimits,
  sourceModelNotice,
} from "./views/agentModels.ts";
import { sharedText, t } from "./views/messages.ts";
import { NewConversationComposer } from "./views/NewConversationComposer.tsx";
import { OpenAttachmentPreview } from "./views/OpenAttachmentPreview.ts";
import { outboxRow } from "./views/outbox-row.ts";
import { queueSender } from "./views/QueueSender.tsx";
import type { QuestionResponse } from "./views/questionAnswers.ts";
import { type PendingMessageRow, SessionView } from "./views/SessionView.tsx";
import type { ShownFile } from "./views/shownFiles.ts";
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
  const queuedEdit = signal<
    | {
        key: string;
        node: string;
        session: string;
        owns: () => boolean;
        id: bigint;
        initialParts: ComposerPart[];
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
  const activeEdit = () => Boolean(editing() || queuedEdit());
  const value = () => (activeEdit() ? edited() : draft.value());
  const setValue = (next: ComposerPart[]) => (activeEdit() ? edited : draft.value).set(next);
  const editable = computed(() => editablePoints(props.snapshot));
  const rawFailedActions = computed(() => failedMessageActions(props.snapshot));
  const failedActions = computed(() =>
    props.snapshot.writes !== undefined &&
    props.client.writesFor(["session.dismissTurn"]) === "allowed"
      ? rawFailedActions()
      : new Map<string, FailedMessageAction>(),
  );
  const editOp = (point: EditPoint): "rewind" | "dismiss" =>
    point.kind === "dismiss" ? "dismiss" : "rewind";
  const beginEdit = (id: string) => {
    if (attaching() || editingBusy() || opBusy("failed-turn") || editing()?.phase === "uncertain")
      return;
    const point: EditPoint | undefined = editable().get(id) ?? failedActions().get(id)?.edit;
    if (!point) return;
    if (queuedEdit()) {
      leaveQueuedEdit(
        isUnchangedQueuedEdit(edited(), queuedEdit()!.initialParts) ? "discard" : "keep",
      );
    }
    if (editing()) leaveEdit();
    edited.set([{ text: point.text }]);
    editing.set({
      key: currentScope(),
      owns: localSends.ownership(props.snapshot.networkId, props.snapshot.nodeId),
      point,
      phase: "ready",
    });
    error.set("");
    composerActions?.focus();
  };
  const retryFailed = async (id: string) => {
    if (
      sendDisabled() ||
      attaching() ||
      editingBusy() ||
      opBusy("failed-turn") ||
      editing()?.phase === "uncertain"
    )
      return;
    const retry = failedActions().get(id)?.retry;
    if (!retry) return;
    const originNetwork = props.snapshot.networkId;
    const originNode = props.snapshot.nodeId;
    const originSession = props.snapshot.selected;
    const originKey = `${originNetwork}/${originNode}/${originSession}`;
    const owns = localSends.ownership(originNetwork, originNode);
    const opKey = JSON.stringify([originKey, "failed-turn"]);
    pendingOps.set(new Set(pendingOps()).add(opKey));
    editingBusy.set(true);
    error.set("");
    unattached.set("");
    switches.dismiss(originKey);
    try {
      await props.client.deleteFailedTurn(retry.target, originNode, originSession);
    } catch (cause) {
      if (cause instanceof Uncertain && owns()) {
        recoverDraft(props.client.drafts, originKey, [{ text: retry.text }]);
      }
      if (!disposed && owns() && sameScope(originNetwork, originNode, originSession)) {
        error.set(
          cause instanceof Uncertain
            ? `${t("devices.uncertain")}. ${cause.message}`
            : String(cause),
        );
      }
      return;
    } finally {
      if (!disposed) {
        const after = new Set(pendingOps());
        after.delete(opKey);
        pendingOps.set(after);
        editingBusy.set(false);
      }
    }
    if (!owns()) return;
    if (disposed || !sameScope(originNetwork, originNode, originSession)) {
      recoverDraft(props.client.drafts, originKey, [{ text: retry.text }]);
      return;
    }
    if (editing()?.point.turn === retry.target.turn) leaveEdit("discard");
    else if (editing()) leaveEdit("keep");
    localSends.enqueue({
      network: originNetwork,
      node: originNode,
      session: originSession,
      parts: [{ text: retry.text }],
      text: retry.text,
      files: [],
      attachments: new Map(),
      steer: false,
      talk: false,
      send: (entry: LocalSend, entryOwns: () => boolean) => {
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
            entryOwns,
          )
          .finally(done);
      },
      onSent: () => askForNotices(),
    });
  };
  const deleteFailed = async (id: string) => {
    if (
      !props.snapshot.connected ||
      attaching() ||
      editingBusy() ||
      opBusy("failed-turn") ||
      editing()?.phase === "uncertain"
    )
      return;
    const target = failedActions().get(id)?.remove;
    if (!target) return;
    const originNetwork = props.snapshot.networkId;
    const originNode = props.snapshot.nodeId;
    const originSession = props.snapshot.selected;
    const originKey = `${originNetwork}/${originNode}/${originSession}`;
    const owns = localSends.ownership(originNetwork, originNode);
    const opKey = JSON.stringify([originKey, "failed-turn"]);
    pendingOps.set(new Set(pendingOps()).add(opKey));
    error.set("");
    unattached.set("");
    try {
      await props.client.deleteFailedTurn(target, originNode, originSession);
      if (
        !disposed &&
        owns() &&
        sameScope(originNetwork, originNode, originSession) &&
        editing()?.point.turn === target.turn
      ) {
        leaveEdit("discard");
      }
    } catch (cause) {
      if (!disposed && owns() && sameScope(originNetwork, originNode, originSession)) {
        error.set(
          cause instanceof Uncertain
            ? `${t("devices.uncertain")}. ${cause.message}`
            : String(cause),
        );
      }
    } finally {
      if (!disposed) {
        const after = new Set(pendingOps());
        after.delete(opKey);
        pendingOps.set(after);
      }
    }
  };
  const beginQueuedEdit = (
    id: string,
    originNode: string,
    originSession: string,
    originScope: string,
  ) => {
    if (
      currentScope() !== originScope ||
      attaching() ||
      editingBusy() ||
      opBusy("edit-queued") ||
      editing()?.phase === "uncertain"
    )
      return;
    const entry = sends().entries.find((item) => String(item.id) === id);
    if (!entry || !canEditQueued(entry)) return;
    const prevQueued = queuedEdit();
    if (prevQueued?.id === entry.id) {
      composerActions?.focus();
      return;
    }
    if (prevQueued) {
      leaveQueuedEdit(
        isUnchangedQueuedEdit(edited(), prevQueued.initialParts) ? "discard" : "keep",
      );
    }
    if (editing()) leaveEdit();
    const initialParts = queuedEditParts(entry.text);
    edited.set(initialParts);
    queuedEdit.set({
      key: originScope,
      node: originNode,
      session: originSession,
      owns: localSends.ownership(props.snapshot.networkId, originNode),
      id: entry.id,
      initialParts,
    });
    error.set("");
    unattached.set("");
    composerActions?.focus();
  };
  const cancelQueuedEdit = () => {
    if (!queuedEdit() || editingBusy()) return;
    leaveQueuedEdit("discard");
    error.set("");
    unattached.set("");
  };
  effect(() => {
    const held = editing();
    if (held?.phase === "uncertain" && editRewound(held.point, props.snapshot.turnRecords)) {
      editing.set({ ...held, phase: "rewound" });
      error.set(
        held.point.kind === "dismiss"
          ? "The Node removed the failed message. Send your edited message when ready."
          : "The Node confirmed the rewind. Send your edited message when ready.",
      );
    }
  });
  let disposed = false;
  const currentScope = () =>
    `${props.snapshot.networkId}/${props.snapshot.nodeId}/${props.snapshot.selected}`;
  const switches = props.client.accountSwitches;
  const ops = conversationOps(currentScope, () => disposed, switches);
  const { error, unattached, compacting, uploading } = ops;
  const openAttachment = OpenAttachmentPreview();
  let routerScope = currentScope();
  let attachmentEpoch = 0;
  let editAttempt: (EditSend & { controller: AbortController; newer?: boolean }) | undefined;
  let queuedEditAttempt: QueuedEditAttempt | undefined;
  const leaveQueuedEdit = (reason: "keep" | "discard" = "keep") => {
    const held = queuedEdit();
    const attempt = queuedEditAttempt;
    queuedEditAttempt = undefined;
    if (held?.owns() && reason !== "discard") {
      if (attempt) attempt.newer = !sameParts(edited(), attempt.typed);
      const recovered = draftAfterQueuedEdit(edited(), held.initialParts, attempt);
      if (recovered.length) recoverDraft(props.client.drafts, held.key, recovered);
    }
    editingBusy.set(false);
    queuedEdit.set(undefined);
    edited.set([]);
  };
  const leaveEdit = (reason: "keep" | "discard" | "sent" = "keep") => {
    if (queuedEdit()) {
      leaveQueuedEdit(reason === "discard" ? "discard" : "keep");
      return;
    }
    const held = editing();
    const attempt = editAttempt;
    editAttempt = undefined;
    attempt?.controller.abort();
    if (held?.owns() && reason !== "discard") {
      if (attempt) attempt.newer = edited() !== attempt.typed;
      const replaced = reason === "sent" ? held.point.text : undefined;
      recoverDraft(props.client.drafts, held.key, draftAfterEdit(edited(), attempt, replaced));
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
    attachmentDownloads.clearScope(previous);
    attachmentDownloads.clearScope(next);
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
  let wasInvalidated = false;
  effect(() => {
    const invalidated = Boolean(props.snapshot.sessionInvalidated);
    if (invalidated && !wasInvalidated) {
      const scope = currentScope();
      attachmentEpoch++;
      attachmentDownloads.clearScope(scope);
      openAttachment?.(undefined, scope);
    }
    wasInvalidated = invalidated;
  });
  effect(() => {
    props.client.wantWrites("router", routerOpen());
  });
  effect(() => {
    props.client.wantWrites("failed-turn", rawFailedActions().size > 0);
  });
  cleanup(() => {
    disposed = true;
    const scope = currentScope();
    openAttachment?.(undefined, scope);
    attachmentDownloads.clearScope(scope);
    leaveEdit();
    props.client.wantWrites("router", false);
    props.client.wantWrites("failed-turn", false);
    files.clear();
  });
  const attaching = signal(false);
  const editingBusy = signal(false);
  const pendingOps = signal<ReadonlySet<string>>(new Set());
  const operationKey = (name: string) => JSON.stringify([currentScope(), name]);
  const switchingAccount = () => switches.target(currentScope());
  const opBusy = (name: string) =>
    (name === "model" && switchingAccount() !== undefined) || pendingOps().has(operationKey(name));
  const modelDisabled = () => opBusy("model") || opBusy("effort") || !props.snapshot.connected;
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
  const composerHistory = computed((previous: readonly string[] | undefined) => {
    const next = sentMessageHistory({
      session: session(),
      items: props.snapshot.items,
      liveIds: props.snapshot.liveIds,
      turnRecords: props.snapshot.turnRecords,
      turnsReady: props.snapshot.turnsReady,
      itemOffsets: props.snapshot.itemOffsets,
      transcriptBase: props.snapshot.transcriptBase,
      transcriptEpoch: props.snapshot.transcriptEpoch,
    });
    return sameHistory(previous, next) ? previous! : next;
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
  const currentProvider = () =>
    session()?.provider
      ? props.snapshot.providers.find((p) => p.id === session()?.provider)
      : undefined;
  const ownBlocked = () => ownModelUnavailable(agent(), session()?.provider ?? "", session());
  const ownDevice = () =>
    props.snapshot.ownKey
      ? props.snapshot.devices.find((device) => device.key === props.snapshot.ownKey)
      : undefined;
  const accountLocked = () => isSessionAccountLocked(agent(), session(), ownDevice());
  const waitingToSwitch = computed(() => {
    if (!agent()?.agentAccounts || accountLocked()) return false;
    const { networkId, nodeId, selected, unsent } = props.snapshot;
    // Upload progress is only displayed for large files. Check the FIFO
    // itself, including replies waiting behind a file and the outbox handoff.
    return (
      localSends
        .forScope(networkId, nodeId, selected)
        .some((m) => m.status === "sending" && (m.files.length > 0 || m.cardReply)) ||
      unsent.some(
        (m) =>
          m.session === selected &&
          m.status === "pending" &&
          (m.cardReply || m.attachments?.length),
      )
    );
  });
  const pickerDisabled = () => modelDisabled() || waitingToSwitch();
  const accountIssue = () =>
    sessionAccountIssue(agent(), props.snapshot.providers, session()?.provider ?? "", session());
  const switchingText = () => t("account.switching").replace("{account}", switchingAccount() ?? "");
  const sendDisabled = () => !!switchingAccount() || ownBlocked() || !!accountIssue();
  const modelNotice = () =>
    session() && !session()!.elsewhere && !session()!.removed
      ? sourceModelNotice({
          agent: agent(),
          providers: props.snapshot.providers,
          providerId: session()!.provider,
          modelId: session()!.model,
          defaultSignInLabel: t("account.defaultSignIn"),
          signedOutNamed: (account) => t("account.signedOutNamed").replace("{account}", account),
          modelUnavailable: (modelName, account) =>
            t("account.modelUnavailable")
              .replace("{model}", modelName)
              .replace("{account}", account),
          unconfirmed: (source) => t("account.unconfirmed").replace("{source}", source),
        })
      : undefined;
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
  const change = async (opKey: string, action: () => Promise<void>, targetAccount?: string) => {
    if (opBusy(opKey)) return;
    const originScope = currentScope();
    const epoch = attachmentEpoch;
    const originNetwork = props.snapshot.networkId;
    const originNode = props.snapshot.nodeId;
    const originSession = props.snapshot.selected;
    const key = operationKey(opKey);
    const uncertain = t("devices.uncertain");
    error.set("");
    const finish =
      targetAccount === undefined ? undefined : switches.begin(originScope, targetAccount);
    if (!finish) pendingOps.set(new Set(pendingOps()).add(key));
    let message: string | undefined;
    try {
      await action();
    } catch (cause) {
      message = cause instanceof Uncertain ? `${uncertain}. ${cause.message}` : String(cause);
      if (
        !finish &&
        epoch === attachmentEpoch &&
        sameScope(originNetwork, originNode, originSession)
      )
        error.set(message);
    } finally {
      if (finish) finish(message);
      else if (!disposed) {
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
  effect(() => {
    const held = queuedEdit();
    if (!held || held.key !== currentScope()) return;
    const entries = props.snapshot.queueEntries === undefined ? undefined : sends().entries;
    if (shouldReleaseQueuedEdit(entries, held.id)) leaveQueuedEdit("keep");
  });
  const renderSender = queueSender(() => sends().entries);
  const queueThumbs = createQueueThumbnails();
  effect(() => {
    const scope = currentScope();
    if (props.snapshot.sessionInvalidated) {
      queueThumbs.clear();
      return;
    }
    const { entries, originals } = sends();
    const bindings: QueueThumbnailBinding[] = [];
    for (const entry of entries) {
      if (entry.sender !== props.snapshot.ownKey || !entry.sentId) continue;
      const original = originals.get(entry.sentId);
      if (!original) continue;
      entry.attachments.forEach((_file, index) => {
        const localFile = original.files[index];
        if (localFile) bindings.push({ scope, sentId: entry.sentId, index, file: localFile });
      });
    }
    queueThumbs.sync(bindings);
  });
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
    if (attaching() || activeEdit()) return;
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
  const canDownloadOwnerBlob = (blob: string) => {
    const snap = props.snapshot;
    if (
      disposed ||
      !snap.selected ||
      snap.sessionInvalidated ||
      !hasDownloadableBlob(snap.items, ownerSessionAttachments(snap), blob)
    )
      return false;
    const live = props.client.snapshot;
    return (
      Boolean(live.selected) &&
      !live.sessionInvalidated &&
      sameScope(snap.networkId, snap.nodeId, snap.selected) &&
      hasDownloadableBlob(live.items, ownerSessionAttachments(live), blob)
    );
  };
  const download = (file: ShownFile) => {
    const originNetwork = props.snapshot.networkId;
    const originNode = props.snapshot.nodeId;
    const originSession = props.snapshot.selected;
    const scope = currentScope();
    const epoch = attachmentEpoch;
    const current = () => {
      const live = props.client.snapshot;
      return (
        !disposed &&
        epoch === attachmentEpoch &&
        sameScope(originNetwork, originNode, originSession) &&
        Boolean(live.selected) &&
        !live.sessionInvalidated &&
        hasDownloadableBlob(live.items, ownerSessionAttachments(live), file.blob)
      );
    };
    if (!current()) return;
    void attachmentDownloads.start({
      scope,
      blob: file.blob,
      isCurrent: current,
      read: (signal) => props.client.downloadFile(file.blob, originNode, signal),
    });
  };
  const preview = (file: ShownFile) => {
    if (!openAttachment || !canDownloadOwnerBlob(file.blob)) return;
    const originNode = props.snapshot.nodeId;
    const scope = currentScope();
    openAttachment({
      file,
      scope,
      read: (maxSize, signal) =>
        props.client.readPreviewFile(file.blob, maxSize, originNode, signal).then((r) => r.data),
      onDownload: () => download(file),
      downloadState: () => attachmentDownloads.state(scope, file.blob),
      downloadBusy: () => attachmentDownloads.busy(),
      clearDownloadError: () => attachmentDownloads.clearError(scope, file.blob),
    });
  };
  const putBackIntoDraft = (parts: ComposerPart[], attachments: ReadonlyMap<string, Attached>) => {
    recoverDraft(props.client.drafts, currentScope(), parts, attachments);
  };
  const send = async (next: ComposerPart[], steer = false, talk = false) => {
    const heldQueued = queuedEdit();
    const held = editing();
    const editValue = edited();
    const keepTalk = () => {
      if (talk && !disposed) setValue(appendDraftParts(next, value()));
    };
    if (heldQueued) {
      if (!props.snapshot.connected || queueEditBusy()) {
        keepTalk();
        return;
      }
      const originNetwork = props.snapshot.networkId;
      const originNode = heldQueued.node;
      const originSession = heldQueued.session;
      const originKey = heldQueued.key;
      const text = sentComposerMessage(next.filter((part) => !part.attachment));
      const attempt: QueuedEditAttempt = {
        typed: editValue,
        spoken: talk ? next : undefined,
        pending: true,
      };
      queuedEditAttempt = attempt;
      const current = () =>
        queuedEditAttempt === attempt &&
        heldQueued.owns() &&
        sameScope(originNetwork, originNode, originSession);
      const saveKey = JSON.stringify([originKey, "edit-queued"]);
      pendingOps.set(new Set(pendingOps()).add(saveKey));
      editingBusy.set(true);
      error.set("");
      unattached.set("");
      switches.dismiss(originKey);
      try {
        await props.client.editQueued(heldQueued.id, text, originNode, originSession);
      } catch (cause) {
        attempt.pending = false;
        if (current()) {
          queuedEditAttempt = undefined;
          editingBusy.set(false);
          keepTalk();
          error.set(
            cause instanceof Uncertain
              ? `${t("devices.uncertain")}. ${cause.message}`
              : String(cause),
          );
        } else if (heldQueued.owns() && (talk || !attempt.newer)) {
          recoverDraft(
            props.client.drafts,
            originKey,
            next.filter((part) => !part.attachment),
          );
        }
        return;
      } finally {
        if (!disposed) {
          const after = new Set(pendingOps());
          after.delete(saveKey);
          pendingOps.set(after);
        }
      }
      attempt.pending = false;
      if (!current()) return;
      const leftover = draftAfterQueuedSave(edited(), editValue, heldQueued.initialParts, talk);
      leaveQueuedEdit("discard");
      if (leftover.length) recoverDraft(props.client.drafts, originKey, leftover);
      return;
    }
    if (sendDisabled() || (held && (editingBusy() || held.phase === "uncertain"))) {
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
    const text = sentComposerMessage(next.filter((part) => !part.attachment));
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
      typed: editValue,
      spoken: talk ? next : undefined,
    };
    editAttempt = attempt;
    const current = () =>
      editAttempt === attempt && held.owns() && sameScope(originNetwork, originNode, originSession);
    editingBusy.set(true);
    if (held.phase === "ready" || held.phase === "refused") {
      try {
        if (held.point.kind === "dismiss") {
          await props.client.dismissTurn(
            held.point.turn,
            originNode,
            originSession,
            attempt.controller.signal,
            held.point.turn,
          );
        } else {
          await props.client.rewindForEdit(
            held.point.item,
            originNode,
            originSession,
            attempt.controller.signal,
          );
        }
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
    attempt.queued = true;
    localSends.enqueue({
      ...enqueue,
      onSent: () => {
        askForNotices();
        if (current()) leaveEdit("sent");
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
        if (talk || !attempt.newer)
          recoverDraft(props.client.drafts, originKey, next, heldAttachments);
      },
    });
  };
  const planWindow = () =>
    !props.snapshot.connected || accountIssue() === "signedOut"
      ? undefined
      : tightestWindow(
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
        disabled={modelDisabled()}
        onValueChange={(effort) => {
          if (modelDisabled()) return;
          void change("effort", () =>
            props.client.setModel({
              provider: session()?.provider ?? "",
              model: session()?.model ?? "",
              effort,
            }),
          );
        }}
      />
      <VandraModelPicker
        testID="session-model"
        class={compactControls() ? "hidden" : undefined}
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
        accountLocked={accountLocked()}
        switching={Boolean(switchingAccount())}
        disabled={pickerDisabled()}
        onValueChange={(choice) => {
          if (pickerDisabled()) return;
          // Re-check live session state at submit time in case a turn queued
          // while the picker was open.
          const live =
            props.client.network
              ?.node(props.snapshot.nodeId)
              ?.sessions.get(props.snapshot.selected) ?? session();
          const runner = agent();
          if (
            !live ||
            !runner ||
            !canSubmitSessionModelChange(runner, live, choice.provider, ownDevice())
          )
            return;
          let targetAccount: string | undefined;
          if (
            runner.agentAccounts &&
            (live.native !== "" || live.turns > 0n) &&
            choice.provider !== live.provider
          ) {
            const target = props.snapshot.providers.find((item) => item.id === choice.provider);
            targetAccount = choice.provider
              ? target?.name || choice.provider
              : t("account.defaultSignIn");
          }
          void change("model", () => props.client.setModel(choice), targetAccount);
        }}
        onManage={props.onManageProviders}
      />
      <If when={agent()?.permissions.length}>
        <WorkspaceChoice
          class={compactControls() ? "hidden" : undefined}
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
  const actionPhase = (
    op: "compact" | "unqueue" | "edit-queued" | "reorder" | "rewind" | "dismiss",
  ) => {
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
  const queueEditBusy = () => queueBusy() || editingBusy() || opBusy("edit-queued");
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
        graphicClass={compactControls() ? "size-5" : undefined}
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
          when={compactControls()}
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
    const originNode = props.snapshot.nodeId;
    const { outbox, pending, originals, previews, queued, mine } = sends();
    const outboxRows: PendingMessageRow[] = outbox.map((m) => {
      const original = originals.get(m.sentId ?? "");
      const dismiss = () => {
        void props.client
          .dismissMessage(m.id, originNode)
          ?.then(() => {
            if (original) localSends.forget(original.id);
          })
          .catch((cause) => ops.setErrorFor(originScope, String(cause)));
      };
      return outboxRow(
        m,
        {
          check: () => {
            void props.client
              .checkMessage(m.id, originNode)
              ?.catch((cause) => ops.setErrorFor(originScope, String(cause)));
          },
          dismiss,
          putBack:
            original || !m.attachments?.length
              ? () => {
                  dismiss();
                  if (original) putBackIntoDraft(original.parts, original.attachments);
                  else putBackIntoDraft([{ text: m.text }], new Map());
                }
              : undefined,
        },
        previews.get(m.sentId ?? "") ?? restoredFiles(m.attachments),
      );
    });

    // The queue shelf shows a waiting message whole, its words and its pictures.
    const unqueued = pending.filter((entry) => !queued.has(entry.id));
    const localRows: PendingMessageRow[] = unqueued.map((entry) => {
      const attachments = previews.get(entry.id) ?? [];
      if (mine.get(entry.id) === SentMessage_State.UNCONFIRMED)
        return {
          key: entry.id,
          text: entry.text,
          attachments,
          status: "uncertain",
          statusLabel: "Delivery unconfirmed. Check the conversation before sending again.",
        };
      const card = entry.cardReply;
      const waiting = card && entry.status === "sending" && entry.startedAtMs === undefined;
      const answered =
        entry.superseded ||
        (card &&
          (waiting || entry.status === "failed") &&
          props.snapshot.replyHistoryReady &&
          hasCardReceipt(props.snapshot, entry.id));
      return {
        key: entry.id,
        sentId: entry.id,
        cardReply: card,
        localCard: card ? (answered ? "answered" : "pending") : undefined,
        text: entry.text,
        attachments,
        status: entry.status,
        statusLabel:
          entry.status === "sending" ? sharedText("unsent.sending") : sharedText("unsent.title"),
        detail: entry.status === "sending" ? undefined : entry.error,
        note:
          entry.status === "uncertain" && !entry.unverified
            ? "Dismissing does not cancel a message the Node may have received."
            : undefined,
        onRetry: !card && entry.status === "failed" ? () => localSends.retry(entry.id) : undefined,
        onPutBack:
          !card && entry.status !== "sending"
            ? () => {
                const taken = localSends.takeBack(entry.id);
                if (taken) putBackIntoDraft(taken.parts, taken.attachments);
              }
            : undefined,
        onDismiss: waiting
          ? () => localSends.withdrawWaiting(entry.id)
          : entry.status !== "sending"
            ? () => localSends.dismiss(entry.id)
            : undefined,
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
        sessionId={props.snapshot.selected}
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
        mediaRevision={() => props.snapshot.mediaGeneration}
        onNearMedia={(blobs, watcher, visible, recover) =>
          props.client.nearImages(blobs, watcher, visible, props.snapshot.media, recover)
        }
        onLoadMedia={loadMedia}
        onDownloadFile={download}
        canDownloadFile={(file) => canDownloadOwnerBlob(file.blob)}
        onPreviewFile={openAttachment ? preview : undefined}
        downloadState={(blob) => attachmentDownloads.state(currentScope(), blob)}
        downloadBusy={() => attachmentDownloads.busy()}
        onClearDownloadError={(blob) => attachmentDownloads.clearError(currentScope(), blob)}
        requests={requests()}
        running={running()}
        runningSince={runningSince(session(), props.snapshot.turnRecords)}
        connected={props.snapshot.connected}
        moreHistory={props.snapshot.moreHistory}
        loadingHistory={props.snapshot.loadingHistory}
        historyLimited={props.snapshot.historyLimited}
        onLoadEarlier={older}
        editableIds={[
          ...new Set([
            ...editable().keys(),
            ...[...failedActions().entries()].filter(([, action]) => action.edit).map(([id]) => id),
          ]),
        ]}
        retryableIds={[...failedActions().entries()]
          .filter(([, action]) => action.retry)
          .map(([id]) => id)}
        deletableIds={[...failedActions().entries()]
          .filter(([, action]) => action.remove)
          .map(([id]) => id)}
        turnRecords={props.snapshot.turnRecords}
        turnsReady={props.snapshot.turnsReady}
        itemOffsets={props.snapshot.itemOffsets}
        transcriptEpoch={props.snapshot.transcriptEpoch}
        transcriptRevision={props.snapshot.transcriptRevision}
        modelName={(id) => catalogModelName(agent(), id, currentProvider(), session()?.provider)}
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
        onRetry={(id) => void retryFailed(id)}
        onDelete={(id) => void deleteFailed(id)}
        replyHistoryReady={props.snapshot.replyHistoryReady}
        a2uiQueue={cardQueue(props.snapshot)}
        a2uiReceipts={props.snapshot.sent}
        a2uiOutbox={cardWrites(props.snapshot.unsent, sends().pending)}
        a2uiSendDisabled={sendDisabled()}
        onDismissA2ui={async (id) => {
          if (localSends.dismiss(id)) return;
          const work = props.client.dismissMessage(id, props.snapshot.nodeId);
          if (!work) throw new Error("The outbox is unavailable.");
          await work;
        }}
        onA2uiReply={
          props.snapshot.sessionInvalidated || session()?.elsewhere
            ? undefined
            : (text, sentId, replace, waiting) => {
                if (switchingAccount()) return Promise.reject<never>(new Error(switchingText()));
                if (sendDisabled())
                  return Promise.reject<never>(
                    new Error(
                      ownBlocked()
                        ? sharedText("session.ownModelOff")
                        : t("account.sessionSignedOut"),
                    ),
                  );
                switches.dismiss(currentScope());
                return sendCardReply(props.client, props.snapshot, text, sentId, replace, waiting);
              }
        }
      />
      <AgentAppDock>
        <View class="min-w-0 shrink min-h-0">
          <AsideKeyboard class="shrink-0">
            <SessionRecovery client={props.client} snapshot={props.snapshot} />

            <If when={editing()}>
              <View class="flex-row items-center gap-2 pb-2">
                <Text size="sm" tone="muted" class="min-w-0 flex-1">
                  {editing()?.phase === "uncertain"
                    ? editing()?.point.kind === "dismiss"
                      ? "Failed message removal unconfirmed. Check again or cancel edit."
                      : "Rewind outcome unconfirmed. Check again or cancel edit."
                    : "Editing a sent message"}
                </Text>
                <If when={editing()?.phase === "uncertain"}>
                  <Button
                    testID="edit-check-rewind"
                    variant="outline"
                    disabled={!props.snapshot.connected}
                    onPress={() => {
                      const original = editing();
                      if (!original) return;
                      const op = editOp(original.point);
                      void props.client
                        .checkSessionCommand(props.snapshot.selected, op)
                        .then(() => {
                          if (disposed || original !== editing()) return;
                          const phase = actionPhase(op);
                          const held = editing();
                          if (held && phase === "accepted") {
                            editing.set({ ...held, phase: "rewound" });
                            error.set(
                              op === "dismiss"
                                ? "The Node removed the failed message. Send your edited message when ready."
                                : "The Node confirmed the rewind. Send your edited message when ready.",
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
                    const held = editing();
                    if (held?.phase === "uncertain") {
                      props.client.abandonSessionCommand(
                        props.snapshot.selected,
                        editOp(held.point),
                      );
                    }
                    const waiting = editingBusy();
                    leaveEdit(!waiting && editing()?.phase === "ready" ? "discard" : "keep");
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
                    <Text size="xs" tone="muted" class="shrink-0">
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
                    switches.dismiss(originScope);
                    void props.client
                      .stop()
                      .catch((cause) => ops.setErrorFor(originScope, String(cause)));
                  }
                : undefined
            }
          >
            <AsideKeyboard>
              <If when={switchingAccount()}>
                <Alert>
                  <AlertDescription>{switchingText()}</AlertDescription>
                </Alert>
              </If>
              <If when={waitingToSwitch() && !switchingAccount()}>
                <Alert>
                  <AlertDescription>{t("account.waitForSend")}</AlertDescription>
                </Alert>
              </If>
              <If when={ownBlocked()}>
                <Alert variant="warning">
                  <AlertDescription>{sharedText("session.ownModelOff")}</AlertDescription>
                  <AlertAction>
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={pickerDisabled()}
                      onPress={() => modelOpen.set(true)}
                    >
                      {sharedText("model.chooseAnother")}
                    </Button>
                  </AlertAction>
                </Alert>
              </If>
              <If when={!modelOpen() && (accountIssue() === "signedOut" || modelNotice())}>
                <Alert variant="warning">
                  <AlertDescription>
                    {modelNotice()?.message || t("account.sessionSignedOut")}
                  </AlertDescription>
                  <If when={!(accountLocked() && accountIssue() === "signedOut")}>
                    <AlertAction>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={pickerDisabled()}
                        onPress={() => modelOpen.set(true)}
                      >
                        {sharedText("model.chooseAnother")}
                      </Button>
                    </AlertAction>
                  </If>
                </Alert>
              </If>
              <If when={compactControls()}>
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
                      renderFrom={renderSender}
                      items={sends().entries.map((entry) => ({
                        id: String(entry.id),
                        ...queueMessage(entry),
                        attachments: entry.attachments.map((file, index) => {
                          const { previews, sources } = sends();
                          const preview =
                            entry.sender === props.snapshot.ownKey
                              ? previews.get(entry.sentId)?.[index]?.image?.blob
                              : undefined;
                          const previewSrc = preview ? sources[preview]?.src : undefined;
                          const thumbSrc =
                            entry.sender === props.snapshot.ownKey && entry.sentId
                              ? queueThumbs.get(originScope, entry.sentId, index)
                              : undefined;
                          return {
                            id: String(index),
                            name: file.name,
                            kind:
                              preview || isQueuedImageAttachment(file.name, file.mediaType)
                                ? ("image" as const)
                                : ("file" as const),
                            src:
                              thumbSrc ??
                              (previewSrc && !previewSrc.startsWith("blob:")
                                ? previewSrc
                                : undefined),
                          };
                        }),
                      }))}
                      paused={!running()}
                      pausedReason="Waiting for you"
                      editing={queuedEdit() ? String(queuedEdit()!.id) : undefined}
                      sending={!props.snapshot.connected || queueEditBusy()}
                      edits
                      onEdit={({ id }) =>
                        beginQueuedEdit(id, originNode, originSession, originScope)
                      }
                      cancelsEdit={!!queuedEdit() && !editingBusy()}
                      onCancelEdit={cancelQueuedEdit}
                      removable
                      onRemove={({ ids }) => {
                        switches.dismiss(originScope);
                        void removeQueued(ids, originNode, originSession).catch((cause) => {
                          ops.setErrorFor(originScope, String(cause));
                        });
                      }}
                      sendsNow={!sendDisabled()}
                      onSendNow={({ id }) => {
                        if (currentScope() !== originScope || sendDisabled()) return;
                        switches.dismiss(originScope);
                        void props.client
                          .unqueue(BigInt(id), true, originNode, originSession)
                          .catch((cause) => {
                            ops.setErrorFor(originScope, String(cause));
                          });
                      }}
                      savesEdits
                      onSaveEdit={({ id, text }) => {
                        if (
                          currentScope() !== originScope ||
                          !props.snapshot.connected ||
                          queueEditBusy()
                        )
                          return;
                        const entry = sends().entries.find((item) => String(item.id) === id);
                        if (!entry || !canEditQueued(entry)) return;
                        const restored = editableRefs(entry.text).restore(text);
                        const saveKey = JSON.stringify([originScope, "edit-queued"]);
                        pendingOps.set(new Set(pendingOps()).add(saveKey));
                        switches.dismiss(originScope);
                        void props.client
                          .editQueued(entry.id, restored, originNode, originSession)
                          .then(() => {
                            const held = queuedEdit();
                            if (!disposed && held?.id === entry.id && held.key === originScope) {
                              const unchanged =
                                isUnchangedQueuedEdit(edited(), held.initialParts) ||
                                composerMessage(edited().filter((part) => !part.attachment)) ===
                                  restored;
                              leaveQueuedEdit(unchanged ? "discard" : "keep");
                            }
                          })
                          .catch((cause) => {
                            ops.setErrorFor(originScope, String(cause));
                          })
                          .finally(() => {
                            if (!disposed) {
                              const after = new Set(pendingOps());
                              after.delete(saveKey);
                              pendingOps.set(after);
                            }
                          });
                      }}
                      reorderable
                      onReorder={({ ids }) => {
                        switches.dismiss(originScope);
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
                history={activeEdit() ? undefined : composerHistory()}
                value={value()}
                onValueChange={(next) => {
                  if (!activeEdit()) files.sync(next);
                  setValue(next);
                  unattached.set("");
                }}
                onAttach={activeEdit() ? undefined : pick}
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
                    value: choiceDisplayLabel(
                      agent(),
                      props.snapshot.providers,
                      chosen(),
                      t("model.default"),
                      t("account.defaultShort"),
                    ),
                    content: (
                      <BaseButton
                        testID="session-option-model"
                        accessibilityLabel="Model"
                        class="h-13 w-full flex-row items-center gap-3 px-4 border-t border-border hover:bg-muted cursor-pointer disabled:cursor-default"
                        disabled={pickerDisabled()}
                        onPress={() => modelOpen.set(true)}
                      >
                        <Icon name="AiChip" size="lg" tone="muted" />
                        <Text size="md" class="flex-1 min-w-0 line-clamp-1">
                          Model
                        </Text>
                        <Text size="sm" tone="muted" class="min-w-0 shrink line-clamp-1">
                          {choiceDisplayLabel(
                            agent(),
                            props.snapshot.providers,
                            chosen(),
                            t("model.default"),
                            t("account.defaultShort"),
                          )}
                        </Text>
                        <If when={!switchingAccount() && planWindow()?.usedFraction !== undefined}>
                          <UsageMeterGraphic
                            variant="bar"
                            tone="quiet"
                            value={planWindow()!.usedFraction! * 100}
                          />
                        </If>
                        <Icon name="ArrowRight01" size="sm" tone="muted" />
                      </BaseButton>
                    ),
                    disabled: pickerDisabled(),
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
                          disabled: modelDisabled(),
                        },
                      ]
                    : []),
                ]}
                tools={compactControls() ? undefined : <Options />}
                trailing={compactControls() ? undefined : <Context />}
                followUps={!activeEdit()}
                followUpMode={followUpBehavior()}
                editingQueued={!!queuedEdit()}
                onCancelEdit={queuedEdit() && !editingBusy() ? cancelQueuedEdit : undefined}
                onSubmit={(next, options) =>
                  void send(next, options.followUp === "steer", options.talk)
                }
                disabled={false}
                attachDisabled={attaching()}
                submitDisabled={
                  attaching() ||
                  editingBusy() ||
                  (queuedEdit()
                    ? !props.snapshot.connected || queueEditBusy()
                    : sendDisabled() || editing()?.phase === "uncertain")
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
                  switches.dismiss(originScope);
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
