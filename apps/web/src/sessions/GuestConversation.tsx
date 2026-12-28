import { create, fromBinary } from "@bufbuild/protobuf";
import {
  Archive02Icon,
  ArrowShrink02Icon,
  Delete02Icon,
  GitCompareIcon,
  MoreHorizontalIcon,
  PencilEdit02Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  decodeItem,
  decodeRequest,
  followLive,
  SessionState,
  type Shared,
  SharedSessionSchema,
  turnId,
} from "@vandra/app";
import { type ReactNode, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  AgentAppColumn,
  AgentAppDock,
  AgentAppHeader,
  AgentAppPanelTrigger,
} from "@/components/agent-app/agent-app";
import { MessageScrollerLoadEarlier } from "@/components/message-scroller-load-earlier";
import { ConversationSkeleton } from "@/components/skeleton-layouts";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Marker, MarkerContent } from "@/components/ui/marker";
import {
  MessageScroller,
  MessageScrollerButton,
  MessageScrollerContent,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageScrollerViewport,
} from "@/components/ui/message-scroller";
import { toast } from "@/components/ui/toast";
import { wholeBlobs } from "../node/blobs.ts";
import { noRows, useCollection } from "../node/hooks.ts";
import { linkLoss } from "../node/retries.ts";
import { ConnectionGate } from "../shared/BrandWait.tsx";
import { contentLang } from "../shared/contentLang.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { MaskedText, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { ArchiveDialog } from "./ArchiveDialog.tsx";
import { runningElsewhere } from "./agentProcess.ts";
import { observeStopped, stopAndArchive } from "./archive.ts";
import { uploader } from "./attachments.ts";
import { noAsksSent, TasksContext, useTasks } from "./backgroundTasks.ts";
import { Compaction } from "./Compaction.tsx";
import { sentMessageHistory } from "./composerHistory.ts";
import { GuestLabels } from "./GuestLabels.tsx";
import type { GuestConnection, GuestConnections } from "./guestConnection.ts";
import {
  canAnswerGuest,
  canStopGuest,
  guestActions,
  guestCommands,
  guestQueries,
  guestSession,
  ownsGuest,
  shareId,
} from "./guestModel.ts";
import { guestConversationRows, guestTranscriptLimit } from "./guestTranscript.ts";
import { ImageOverlay } from "./ImageOverlay.tsx";
import { ImageCache } from "./imageCache.ts";
import { ImagesContext } from "./images.tsx";
import { commandsWaitForNextMessage } from "./levelNotice.ts";
import { MentionSuggestions } from "./MentionSuggestions.tsx";
import { canSend } from "./model.ts";
import type { ModelChange } from "./modelChoice.ts";
import { PermissionRequest } from "./PermissionRequest.tsx";
import { levelName } from "./Permissions.tsx";
import { LatestGuard, PermissionQueue } from "./paramQueue.ts";
import {
  hasPendingModelOrEffort,
  joinNotices,
  pendingPermissionNotice,
  permissionApplyFailure,
} from "./pendingTurnSettings.ts";
import { usePanelPlaces } from "./preview.tsx";
import { QuestionsRequest } from "./QuestionsRequest.tsx";
import { createQueuedEditGuard, QueuedMessages, unqueueForEdit } from "./QueuedMessages.tsx";
import { RenameDialog } from "./RenameDialog.tsx";
import { RequestWaiting, requestsStatus, shownFirst, UnknownRequest } from "./Requests.tsx";
import { useChangesPage } from "./SessionChanges.tsx";
import {
  SessionComposer,
  type SessionComposerHandle,
  useComposerState,
} from "./SessionComposer.tsx";
import { SessionTools } from "./SessionTools.tsx";
import { ShareEnded } from "./ShareEnded.tsx";
import { DeliveryNotice, TranslationState, TranslationView } from "./Translation.tsx";
import { noAsks, PendingTurn, TurnView } from "./TurnView.tsx";
import { turnRecords } from "./turns.ts";
import { keyedFiles, UserMessage } from "./UserMessage.tsx";
import { useGuestTranscript } from "./useGuestTranscript.ts";

export function GuestConversation({
  shared,
  guests,
  onRemove,
}: {
  shared: Shared;
  guests: GuestConnections;
  onRemove?: (() => Promise<void>) | undefined;
}) {
  const [connection, setConnection] = useState<GuestConnection>();
  const id = shareId(shared.id);
  const current = useRef(shared);
  current.current = shared;
  useEffect(() => {
    const connection = guests.acquire(current.current);
    setConnection(connection);
    return () => guests.release(id);
  }, [guests, id]);
  return (
    connection && (
      <ConnectedGuest
        key={shareId(shared.id)}
        shared={shared}
        connection={connection}
        guests={guests}
        onRemove={onRemove}
      />
    )
  );
}

function ConnectedGuest({
  shared,
  connection,
  guests,
  onRemove,
}: {
  shared: Shared;
  connection: GuestConnection;
  guests: GuestConnections;
  onRemove?: (() => Promise<void>) | undefined;
}) {
  const snapshot = useSyncExternalStore(connection.subscribe, connection.snapshot);
  const [notice, setNotice] = useState("");
  return (
    <ConnectionGate
      synced={!!snapshot.view}
      state={
        snapshot.state === "ended"
          ? "closed"
          : snapshot.state === "waiting"
            ? "connecting"
            : snapshot.state
      }
      failure={
        <>
          <AgentAppHeader
            title={<MaskedText value={shared.grant!.title} />}
            actions={<GuestMenu onRemove={onRemove} onError={setNotice} />}
          />
          {notice && <PrivateError role="alert">{notice}</PrivateError>}
          <ShareEnded />
        </>
      }
    >
      {snapshot.state !== "ended" && connection.client && (
        <GuestContent shared={shared} connection={connection} guests={guests} onRemove={onRemove} />
      )}
    </ConnectionGate>
  );
}

function GuestContent({
  shared,
  connection,
  guests,
  onRemove,
}: {
  shared: Shared;
  connection: GuestConnection;
  guests: GuestConnections;
  onRemove?: (() => Promise<void>) | undefined;
}) {
  const snapshot = useSyncExternalStore(connection.subscribe, connection.snapshot);
  const view =
    snapshot.view ??
    create(SharedSessionSchema, {
      title: shared.grant!.title,
      sharer: shared.grant!.sharer,
      level: shared.grant!.level,
      expiresMs: shared.grant!.expiresMs,
    });
  const client = connection.client!;
  const namespace = `share/${shareId(shared.id)}`;
  const requestsRows = useCollection(client, `${namespace}/requests`) ?? noRows;
  const turnRows = useCollection(client, `${namespace}/turns`) ?? noRows;
  const { records } = useMemo(() => turnRecords(turnRows), [turnRows]);
  const frozen = shared.grant!.scope?.kind.case === "snapshot";
  const { entries, base, epoch, loading, loadEarlier } = useGuestTranscript(
    client,
    `${namespace}/transcript`,
  );
  const live = useGuestLive(connection, frozen ? undefined : `${namespace}/live`);
  const actions = guestActions(view.level);
  const session = useMemo(() => guestSession(view, shared.grant!), [view, shared.grant]);
  const commands = useMemo(
    () => guestCommands(client, shared.id, view.level),
    [client, shared.id, view.level],
  );
  const queries = useMemo(
    () => guestQueries(client, shared.id, view.level),
    [client, shared.id, view.level],
  );
  const cache = useMemo(() => new ImageCache(wholeBlobs(client)), [client]);
  useEffect(() => () => cache.close(), [cache]);
  const own = (guest: Parameters<typeof ownsGuest>[0]) =>
    ownsGuest(guest, shared.id, guests.identity.network, guests.identity.keypair.publicKey);
  const requests = requestsRows
    .map((r) => decodeRequest(r.data))
    .filter((r) => canAnswerGuest(view.level, r, own(r.guest)));
  const current = shownFirst(requests);
  const asking = useMemo(() => new Set(requests.map((r) => r.call).filter(Boolean)), [requests]);
  const stoppable = view.running && canStopGuest(view.level, view.ownTurn);
  const shown = useMemo(
    () =>
      guestConversationRows(
        entries.map(decodeItem),
        live,
        session,
        view.starting,
        base,
        epoch,
        records,
      ),
    [entries, live, session, view.starting, base, epoch, records],
  );
  const composerHistory = useMemo(
    () =>
      sentMessageHistory(
        shown,
        (guest) =>
          ownsGuest(guest, shared.id, guests.identity.network, guests.identity.keypair.publicKey),
        view.translations,
      ),
    [
      shown,
      shared.id,
      guests.identity.network,
      guests.identity.keypair.publicKey,
      view.translations,
    ],
  );
  const taskIndex = useTasks(shown, view.backgroundCalls, view.session?.asks ?? noAsksSent);
  const [notice, setNotice] = useState("");
  const [modelError, setModelError] = useState("");
  const [permissionError, setPermissionError] = useState("");
  const permissionQueue = useRef<PermissionQueue | null>(null);
  if (!permissionQueue.current) {
    permissionQueue.current = new PermissionQueue(session.permissionRevision);
  }
  const choiceGuard = useRef(new LatestGuard());
  const sessionRef = useRef(session);
  sessionRef.current = session;
  useEffect(() => {
    permissionQueue.current?.sync(session.permissionRevision);
  }, [session.permissionRevision]);
  useEffect(() => {
    if (!session.id) return;
    const queue = permissionQueue.current;
    const guard = choiceGuard.current;
    queue?.reset(sessionRef.current.permissionRevision);
    guard.reset();
    setNotice("");
    setModelError("");
    setPermissionError("");
    return () => {
      queue?.invalidate();
      guard.reset();
    };
  }, [session.id]);
  const archiveLifetime = useRef(new AbortController());
  useEffect(() => {
    const lifetime = new AbortController();
    archiveLifetime.current = lifetime;
    return () => lifetime.abort();
  }, []);
  const [archiving, setArchiving] = useState(false);
  const archiveBusy = useRef(false);
  const archive = async (confirmed = false) => {
    if (archiveBusy.current) return;
    if (view.running && !confirmed) {
      setArchiving(true);
      return;
    }
    archiveBusy.current = true;
    try {
      await act(
        stopAndArchive(
          {
            cancelForArchive: () => commands.archiveLeaf(session.id, true),
            archive: () => commands.archiveLeaf(session.id),
          },
          view.running
            ? () =>
                observeStopped(
                  client,
                  namespace,
                  "session",
                  (data) => !fromBinary(SharedSessionSchema, data).running,
                  archiveLifetime.current.signal,
                )
            : undefined,
          archiveLifetime.current.signal,
        ),
      );
    } finally {
      archiveBusy.current = false;
    }
  };
  const [renaming, setRenaming] = useState(false);
  const [aside, setAside] = useState("");
  const [editingQueued, setEditingQueued] = useState<bigint>();
  const queuedEditRef = useRef<ReturnType<typeof createQueuedEditGuard> | null>(null);
  queuedEditRef.current ??= createQueuedEditGuard();
  const queuedEdit = queuedEditRef.current;
  const composer = useRef<SessionComposerHandle>(null);
  const composerState = useComposerState(uploader(commands));
  const { releaseEdit } = composerState;
  useEffect(() => {
    if (editingQueued !== undefined && !view.queued.some((q) => q.id === editingQueued)) {
      releaseEdit();
      setEditingQueued(undefined);
    }
  }, [editingQueued, view.queued, releaseEdit]);
  const { page: changes, open: openChanges } = useChangesPage(queries, session);
  usePanelPlaces(useMemo(() => [changes], [changes]));
  const act = async (result: ReturnType<typeof commands.cancel>) => {
    try {
      const out = await result;
      setNotice(out.accepted ? "" : t("command.rejected", { message: out.message }));
    } catch {
      setNotice(t("guest.unreachable"));
    }
  };
  const setChoice = async (choice: ModelChange) => {
    const seq = choiceGuard.current.next();
    try {
      const out = await commands.updateSession(session.id, choice);
      if (!choiceGuard.current.isCurrent(seq)) return;
      setModelError(out.accepted ? "" : t("command.rejected", { message: out.message }));
    } catch {
      if (!choiceGuard.current.isCurrent(seq)) return;
      setModelError(t("guest.unreachable"));
    }
  };
  const setPermission = (level: string) => {
    const agentId = session.agent;
    void permissionQueue.current!.submit(
      level,
      session.permissionRevision,
      (nextLevel, rev) => commands.setPermission(session.id, nextLevel, rev),
      (result) => {
        if (!result.accepted) {
          setPermissionError(
            result.conflict
              ? t("permission.conflict")
              : result.transportError
                ? t("guest.unreachable")
                : t("command.rejected", { message: result.message }),
          );
          return;
        }
        setPermissionError("");
        if (
          commandsWaitForNextMessage(
            agentId,
            result.level,
            sessionRef.current.state === SessionState.RUNNING,
          )
        ) {
          toast.add({ title: t("permission.nextMessage") });
        }
      },
    );
  };
  const masked = useMasking();
  const applyFailure = permissionApplyFailure(session);
  const applyError = applyFailure
    ? applyFailure.activeLevel
      ? t("permission.failedGuestKeeping", {
          level: view.agent
            ? levelName(view.agent, applyFailure.activeLevel)
            : applyFailure.activeLevel,
        })
      : t("permission.failedGuest")
    : "";
  const activeTurn =
    session.state === SessionState.RUNNING && session.turns > 0n
      ? records.find((r) => r.id === turnId(session.turns) && !r.outcome)
      : undefined;
  const guestProviderLabel = (id: string) =>
    id === ""
      ? t("model.own", { agent: view.agent?.name ?? session.agent })
      : view.providers.find((p) => p.id === id)?.name || t("model.unknownProvider");
  const elsewhere =
    actions.manage && !session.elsewhere
      ? runningElsewhere(undefined, session.provider, activeTurn?.provider)
      : undefined;
  const pendingPermission = actions.manage ? pendingPermissionNotice(session) : undefined;
  const pendingChoice = actions.manage && hasPendingModelOrEffort(session, activeTurn);
  const pendingTurnText = [
    elsewhere
      ? t("session.runningElsewhere", {
          chosen: guestProviderLabel(session.provider),
          running: guestProviderLabel(elsewhere.running),
        })
      : "",
    pendingPermission
      ? t("permission.runningElsewhere", {
          chosen: view.agent
            ? levelName(view.agent, pendingPermission.chosen)
            : pendingPermission.chosen,
          running: view.agent
            ? levelName(view.agent, pendingPermission.running)
            : pendingPermission.running,
        })
      : "",
    pendingChoice ? t("session.modelNextTurn") : "",
  ]
    .filter(Boolean)
    .join(" ");
  const guestNotice = joinNotices({
    permissionError,
    applyError,
    modelError,
    otherNotice: notice,
  });
  const last = shown.at(-1);
  const ready = snapshot.state === "connected" && !!snapshot.view;
  // composerBox is the message box: under the conversation (main), or
  // under an image over it, the same draft in both.
  const composerBox = (main: boolean) => (
    <SessionComposer
      key={namespace}
      {...(main ? { ref: composer, focusOnOpen: !renaming && !archiving } : {})}
      state={composerState}
      history={composerHistory}
      status={view.running && stoppable ? "running" : "ready"}
      canSend={(text, files) => ready && canSend(session, text, files)}
      onSend={(text, attachments, steer) =>
        commands.send(session.id, text, attachments, steer && stoppable)
      }
      {...(editingQueued !== undefined
        ? {
            editing: {
              mode: "queued" as const,
              onCancel: () => setEditingQueued(undefined),
              onSave: (text: string) =>
                queuedEdit.save(commands, session.id, editingQueued, text, (savedId) =>
                  setEditingQueued((cur) => (cur === savedId ? undefined : cur)),
                ),
            },
          }
        : {})}
      upload={uploader(commands)}
      inlineFiles={view.agent?.inlineFiles ?? false}
      {...(stoppable ? { onStop: () => void act(commands.cancel(session.id)) } : {})}
      {...(pendingTurnText
        ? {
            above: (
              <Alert variant="info">
                <AlertDescription>{pendingTurnText}</AlertDescription>
              </Alert>
            ),
          }
        : {})}
      notice={privateText(guestNotice, masked)}
      {...(actions.manage
        ? {
            suggestions: (
              <MentionSuggestions
                client={queries}
                where={{ sessionId: session.id }}
                conversations={false}
              />
            ),
            tools: (
              <SessionTools
                agent={view.agent}
                providers={view.providers}
                canSwitchAccount={false}
                choice={{
                  provider: session.provider,
                  model: session.model,
                  effort: session.effort,
                }}
                onChoiceChange={(choice) => void setChoice(choice)}
                level={session.permission}
                onLevelChange={(level) => setPermission(level)}
              />
            ),
          }
        : {})}
      {...(current
        ? {
            request:
              current.kind.case === "questions" ? (
                <QuestionsRequest key={current.id} request={current} commands={commands} />
              ) : current.kind.case === "permission" ? (
                <PermissionRequest key={current.id} request={current} commands={commands} />
              ) : (
                <UnknownRequest />
              ),
            requestStatus: requestsStatus(requests),
          }
        : {})}
      {...(current?.kind.case === "questions"
        ? {
            aside: aside === current.id,
            onAsideChange: (value: boolean) => setAside(value ? current.id : ""),
          }
        : {})}
    />
  );
  if (masked)
    return (
      <>
        <AgentAppHeader />
        <EmptyNote label="***" />
      </>
    );
  const conversationView = (
    <ImagesContext value={cache}>
      <TasksContext value={taskIndex}>
        <AgentAppHeader
          title={<MaskedText value={view.title} />}
          actions={
            <>
              <GuestLabels sharer={view.sharer} level={view.level} expiresMs={view.expiresMs} />
              {snapshot.state !== "connected" && (
                <Badge variant="outline" role="status">
                  {t("connection.disconnected")}
                </Badge>
              )}
              {actions.manage && view.session && <AgentAppPanelTrigger />}
              <GuestMenu onRemove={onRemove} onError={setNotice}>
                {actions.manage && view.session && (
                  <>
                    {openChanges && (
                      <DropdownMenuItem onClick={openChanges}>
                        <HugeiconsIcon icon={GitCompareIcon} strokeWidth={2} />
                        {t("changes.title")}
                      </DropdownMenuItem>
                    )}
                    <DropdownMenuItem onClick={() => setRenaming(true)}>
                      <HugeiconsIcon icon={PencilEdit02Icon} strokeWidth={2} />
                      {t("session.rename")}
                    </DropdownMenuItem>
                    {!session.elsewhere && (
                      <DropdownMenuItem
                        disabled={!view.agent?.compact}
                        onClick={() => void act(commands.compact(session.id))}
                      >
                        <HugeiconsIcon icon={ArrowShrink02Icon} strokeWidth={2} />
                        {t("usage.compact")}
                      </DropdownMenuItem>
                    )}
                    <DropdownMenuItem onClick={() => void archive()}>
                      <HugeiconsIcon icon={Archive02Icon} strokeWidth={2} />
                      {t("session.archive")}
                    </DropdownMenuItem>
                  </>
                )}
              </GuestMenu>
            </>
          }
        />
        <ImageOverlay rows={shown} {...(actions.send ? { dock: composerBox(false) } : {})}>
          <div className="relative flex min-h-0 flex-1 flex-col">
            <MessageScrollerProvider autoScroll>
              <MessageScroller className="min-h-0 flex-1">
                <MessageScrollerViewport
                  aria-label={t("session.conversation")}
                  lang={contentLang}
                  className="overflow-x-hidden"
                >
                  <AgentAppColumn render={<MessageScrollerContent />} className="py-4">
                    {epoch.length === 0 && (
                      <MessageScrollerItem>
                        <ConversationSkeleton label={t("session.loading")} />
                      </MessageScrollerItem>
                    )}
                    {shared.grant!.scope?.kind.case !== "whole" && (
                      <MessageScrollerItem>
                        <Marker variant="separator">
                          <MarkerContent>{t("guest.start")}</MarkerContent>
                        </Marker>
                      </MessageScrollerItem>
                    )}
                    {shown.map((row) => {
                      const id = row.kind === "turn" ? row.id : row.entry.id;
                      return (
                        <MessageScrollerItem key={id} messageId={id}>
                          {row.kind === "user" ? (
                            <UserMessage entry={row.entry} turn={row.turn} />
                          ) : row.kind === "compaction" ? (
                            <Compaction entry={row.entry} />
                          ) : (
                            <TurnView
                              row={row}
                              asking={row === last ? asking : noAsks}
                              last={row === last}
                              connection={
                                row === last
                                  ? linkLoss(snapshot.state, snapshot.retries)
                                  : undefined
                              }
                            />
                          )}
                        </MessageScrollerItem>
                      );
                    })}
                    {current && (
                      <MessageScrollerItem messageId={current.id}>
                        <RequestWaiting request={current} />
                      </MessageScrollerItem>
                    )}
                    {view.running &&
                      !current &&
                      !(last?.kind === "turn" && last.state === "running") && (
                        <MessageScrollerItem>
                          <PendingTurn since={undefined} />
                        </MessageScrollerItem>
                      )}
                    {keyedFiles(view.waiting).map(({ name: text, key }) => (
                      <MessageScrollerItem key={key}>
                        <UserMessage
                          entry={{
                            kind: "message",
                            id: `waiting:${key}`,
                            role: "user",
                            text,
                            live: false,
                          }}
                          footer={
                            <span role="status">{t("guest.waiting", { name: view.sharer })}</span>
                          }
                        />
                      </MessageScrollerItem>
                    ))}
                    {frozen && (
                      <MessageScrollerItem>
                        <Marker variant="separator">
                          <MarkerContent>{t("guest.end", { name: view.sharer })}</MarkerContent>
                        </Marker>
                      </MessageScrollerItem>
                    )}
                  </AgentAppColumn>
                </MessageScrollerViewport>
                {base > 0n && entries.length < guestTranscriptLimit && (
                  <MessageScrollerLoadEarlier
                    loading={loading}
                    loadingLabel={t("session.loadingEarlier")}
                    onClick={loadEarlier}
                  >
                    {t("session.earlier")}
                  </MessageScrollerLoadEarlier>
                )}
                <MessageScrollerButton
                  direction="end"
                  labels={{ scrollToEnd: t("scroller.end"), scrollToStart: t("scroller.start") }}
                />
              </MessageScroller>
            </MessageScrollerProvider>
            {actions.send && (
              <AgentAppDock>
                {view.translation && (
                  <p className="text-xs text-muted-foreground">
                    {t("translation.by", {
                      provider: view.translation.name,
                      model: view.translation.model,
                    })}
                  </p>
                )}
                {view.translations
                  .filter((v) => v.uncertain || v.delivering)
                  .map((v) => (
                    <DeliveryNotice
                      key={v.entry.toString()}
                      client={client}
                      session={session.id}
                      copy={v}
                    />
                  ))}
                {view.queued.map(
                  (entry) =>
                    entry.translation?.failed &&
                    own(entry.guest) && (
                      <TranslationState
                        key={entry.translation.attempt}
                        entry={entry}
                        showText
                        client={client}
                        session={session.id}
                        commands={commands}
                        onLoad={(text, attachments) => composer.current?.load(text, attachments)}
                      />
                    ),
                )}
                {view.starting?.translation &&
                  (own(view.starting.guest) ? (
                    <TranslationState
                      key={view.starting.translation.attempt}
                      entry={view.starting}
                      client={client}
                      session={session.id}
                      commands={commands}
                      onLoad={(text, attachments) => composer.current?.load(text, attachments)}
                    />
                  ) : (
                    !view.starting.translation.failed && (
                      <p role="status" className="text-sm text-muted-foreground">
                        {t("translation.sending")}
                      </p>
                    )
                  ))}
                <QueuedMessages
                  client={client}
                  own={own}
                  session={session}
                  queue={
                    view.translationFailures.length
                      ? view.queued.filter((entry) => !entry.translation?.failed)
                      : view.queued
                  }
                  commands={commands}
                  editing={editingQueued !== undefined ? String(editingQueued) : null}
                  canReorder={false}
                  canSteer={stoppable}
                  onLoad={(text, attachments) => composer.current?.load(text, attachments)}
                  onEdit={(message) => {
                    if (!queuedEdit.canStart()) return;
                    if (message.command?.kind.case === "compact") {
                      void unqueueForEdit(commands, session.id, message, (text, attachments) =>
                        composer.current?.load(text, attachments),
                      );
                      return;
                    }
                    setEditingQueued(message.id);
                    composer.current?.edit(message.text, []);
                  }}
                  onCancelEdit={() => {
                    if (!queuedEdit.canStart()) return;
                    composer.current?.cancelEdit();
                    setEditingQueued(undefined);
                  }}
                />
                {composerBox(true)}
              </AgentAppDock>
            )}
            {!actions.send && notice && <PrivateError>{notice}</PrivateError>}
          </div>
        </ImageOverlay>
        <ArchiveDialog
          open={archiving}
          onClose={() => setArchiving(false)}
          onConfirm={() => {
            setArchiving(false);
            void archive(true);
          }}
        />
        <RenameDialog
          session={renaming ? session : undefined}
          commands={commands}
          onClose={() => setRenaming(false)}
        />
      </TasksContext>
    </ImagesContext>
  );
  return (
    <TranslationView settings={view.translation} copies={view.translations}>
      {conversationView}
    </TranslationView>
  );
}

function GuestMenu({
  onRemove,
  onError,
  children,
}: {
  onRemove?: (() => Promise<void>) | undefined;
  onError: (notice: string) => void;
  children?: ReactNode;
}) {
  const [removing, setRemoving] = useState(false);
  const remove = async () => {
    if (!onRemove || removing) return;
    setRemoving(true);
    onError("");
    try {
      await onRemove();
    } catch {
      onError(t("guest.removeFailed"));
    } finally {
      setRemoving(false);
    }
  };
  if (!children && !onRemove) return null;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        disabled={removing}
        render={<Button variant="ghost" size="icon-sm" aria-label={t("session.menu")} />}
      >
        <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {children}
        {onRemove && (
          <DropdownMenuItem variant="destructive" disabled={removing} onClick={() => void remove()}>
            <HugeiconsIcon icon={Delete02Icon} strokeWidth={2} />
            {t("queue.remove")}
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function useGuestLive(connection: GuestConnection, name?: string) {
  const [items, setItems] = useState<ReturnType<typeof decodeItem>[]>([]);
  useEffect(() => {
    setItems([]);
    if (!name) return;
    return followLive(connection.client!, name, setItems);
  }, [connection, name]);
  return items;
}
