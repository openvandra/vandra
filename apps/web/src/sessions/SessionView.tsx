import { MoreHorizontalIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import type { NodeIdentity, SessionUsage as SessionUsageRow } from "@vandra/app";
import {
  AGENT_COMMANDS,
  type Agent,
  type AppCommands,
  decodeAgentProcess,
  decodeItem,
  decodeSessionCommands,
  earlierCount,
  newId,
  openingPlace,
  PROCESSES,
  type Prompt,
  type Provider,
  type Reach,
  type Request,
  type Review,
  type Session,
  SessionState,
  type Share,
  transcriptLog,
  turnId,
  turnsCollection,
} from "@vandra/app";
import {
  memo,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  AgentAppColumn,
  AgentAppDock,
  AgentAppHeader,
  AgentAppPanelTrigger,
} from "@/components/agent-app/agent-app";
import type { AppProject } from "@/components/agent-app/project-picker";
import { MessageDivider } from "@/components/message-divider";
import { MessageScrollerLoadEarlier } from "@/components/message-scroller-load-earlier";
import { Alert, AlertAction, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Marker, MarkerContent } from "@/components/ui/marker";
import {
  MessageScroller,
  MessageScrollerButton,
  type MessageScrollerButtonLabels,
  MessageScrollerContent,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageScrollerViewport,
  useMessageScroller,
} from "@/components/ui/message-scroller";
import { toast } from "@/components/ui/toast";
import { useSetFold } from "@/hooks/use-fold";
import { noRows, useCollection, useLog } from "../node/hooks.ts";
import type { KeptCommands, MessageFile, Unsent } from "../node/keptCommands.ts";
import type { LinkLoss } from "../node/retries.ts";
import { contentLang } from "../shared/contentLang.ts";
import { DiagnosticsButton } from "../shared/DiagnosticsButton.tsx";
import { pageDiagnostics } from "../shared/diagnostics.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { MaskedText, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { getMessageLocale, t } from "../shared/messages.ts";
import { describePage } from "../shared/pageState.ts";
import { useMessages } from "../shared/useMessages.ts";
import { runningElsewhere } from "./agentProcess.ts";
import { uploader } from "./attachments.ts";
import { BackgroundWorkButton } from "./BackgroundWorkButton.tsx";
import { TasksContext, useTasks } from "./backgroundTasks.ts";
import { backgroundWork } from "./backgroundWork.ts";
import { CatchingUp } from "./CatchingUp.tsx";
import { ClaudeMemoryMenu } from "./ClaudeMemoryMenu.tsx";
import { CommandFollowers, commandPage } from "./CommandPages.tsx";
import { CommandSuggestions } from "./CommandSuggestions.tsx";
import { Compaction } from "./Compaction.tsx";
import { usagePage } from "./ConversationUsage.tsx";
import { commandsFor } from "./commands.ts";
import { compactAction } from "./compact.ts";
import { sentMessageHistory } from "./composerHistory.ts";
import { ElsewhereTakeOver } from "./ElsewhereTakeOver.tsx";
import { SentFollow } from "./endOnSend.ts";
import { FlowProgressButton } from "./FlowProgressButton.tsx";
import { HandoffDialog } from "./HandoffDialog.tsx";
import { useHandoffWelcome } from "./handoffWelcome.ts";
import { ImageOverlay } from "./ImageOverlay.tsx";
import { LinkPrompt } from "./LinkPrompt.tsx";
import { commandsWaitForNextMessage } from "./levelNotice.ts";
import { shownLink } from "./linkPrompt.ts";
import { MentionHere } from "./MentionLook.tsx";
import { MentionSuggestions } from "./MentionSuggestions.tsx";
import {
  approvals,
  canCancel,
  canSend,
  compacting,
  composerStatus,
  conversation,
  runningTurnStart,
  turnNotice,
  turnPrompts,
} from "./model.ts";
import type { ModelChange } from "./modelChoice.ts";
import { moment } from "./moment.ts";
import { NameVia } from "./NameVia.ts";
import { NodeNote } from "./NodeNote.tsx";
import { useNodeUpdates } from "./nodeUpdates.tsx";
import { PendingMessage } from "./PendingMessage.tsx";
import { PermissionRequest } from "./PermissionRequest.tsx";
import { levelName } from "./Permissions.tsx";
import { ProcessLabel } from "./ProcessLabel.tsx";
import { AccountSwitchGuard, LatestGuard, PermissionQueue } from "./paramQueue.ts";
import {
  hasPendingModelOrEffort,
  joinNotices,
  pendingPermissionNotice,
  permissionApplyFailure,
} from "./pendingTurnSettings.ts";
import type { PlanLimits } from "./planLimits.ts";
import { useOpenPages, usePanelPlaces, useShow, useUpdatePage } from "./preview.tsx";
import { sessionTitle } from "./projects.ts";
import { QuestionsRequest } from "./QuestionsRequest.tsx";
import { createQueuedEditGuard, QueuedMessages, unqueueForEdit } from "./QueuedMessages.tsx";
import { RequestWaiting, requestsStatus, shownFirst, UnknownRequest } from "./Requests.tsx";
import { ReviewRequest, ReviewWaiting } from "./ReviewRequest.tsx";
import { useSessionRouter } from "./RouterSettings.tsx";
import { callPlace } from "./revealCall.ts";
import { navigate, routeHref } from "./route.ts";
import { keepRows } from "./rowIdentity.ts";
import type { RunningCommand } from "./runningCommands.ts";
import { SecretRequest } from "./SecretRequest.tsx";
import { useChangesPage } from "./SessionChanges.tsx";
import {
  SessionComposer,
  type SessionComposerHandle,
  useComposerState,
} from "./SessionComposer.tsx";
import { type SessionAction, SessionMenuItems } from "./SessionMenuItems.tsx";
import { SessionTools } from "./SessionTools.tsx";
import { ShareDialog } from "./ShareDialog.tsx";
import { ShareSelectionBar, ShareSelectionContext } from "./ShareSelection.tsx";
import { StartRequests } from "./StartRequest.tsx";
import { SubagentsContext } from "./Subagent.tsx";
import { scrollerSummary } from "./scrollerSummary.ts";
import { type SelectionScope, selectedIds, toggleShareSelection } from "./sharing.ts";
import { HandoffWelcome } from "./TemporaryDevice.tsx";
import { TranscriptFind } from "./TranscriptFind.tsx";
import { TranscriptLoading } from "./TranscriptLoading.tsx";
import { TranscriptReading } from "./TranscriptReading.tsx";
import {
  DeliveryNotice,
  TranslationButton,
  TranslationState,
  TranslationView,
} from "./Translation.tsx";
import { TurnFailure } from "./TurnFailure.tsx";
import { noAsks, PendingTurn, TurnView } from "./TurnView.tsx";
import { outgoingCopy } from "./translation.ts";
import { sessionNote } from "./turnNote.ts";
import {
  elsewhereSince,
  keptByFork,
  type Row,
  rewindPoint,
  rows,
  runningSince,
  startsTurn,
  turnRecords,
} from "./turns.ts";
import { viaName } from "./turnVia.ts";
import { UnarchiveButton } from "./UnarchiveButton.tsx";
import { UnsentMessages } from "./UnsentMessages.tsx";
import { UserMessage } from "./UserMessage.tsx";
import { pendingUnsent, settledSentIds, shownStarting } from "./unsent.ts";
import { BridgeNodes } from "./useBridging.ts";
import { useLiveItems } from "./useLiveItems.ts";
import { useMinute, useOwnTemporary } from "./useOwnTemporary.ts";
import { useSessionQueue } from "./useSessionQueue.ts";

interface Props {
  node?: NodeIdentity;
  routeNode?: string;
  // nodeKey is the key of the Node the session is on.
  nodeKey?: string;
  client: Remote;
  // link is how the link to the Node stands while it is lost.
  link?: LinkLoss | undefined;
  commands: AppCommands;
  session: Session;
  agent: Agent | undefined;
  // providers are its agent's.
  providers: Provider[];
  translationProviders?: Provider[];
  limits: PlanLimits;
  project: AppProject | undefined;
  requests: Request[];
  // prompts are the Node's prompts, of every session.
  prompts?: Prompt[];
  usage: SessionUsageRow | undefined;
  // menu is the conversation's own menu items, as the sidebar has them.
  menu?: ReactNode;
  // open is a menu or background command action for this conversation;
  // onOpened says it was taken.
  open?: SessionAction | RunningCommand | undefined;
  onOpened?: () => void;
  reach: Reach;
  shares: Share[];
  reviews: Review[];
  // machine is the Node the session is on.
  machine?: NodeIdentity;
  // ownKey is this device's key.
  ownKey?: string;
  // unsent are the messages written to the machine that it has yet to
  // take, and kept those it keeps until it does.
  unsent?: Unsent[];
  kept?: Pick<KeptCommands, "send" | "remove" | "sendMessage" | "settle" | "sender">;
  // machineName names the machine, for while it is out of reach.
  machineName?: string;
}

export function SessionView({
  node,
  routeNode,
  nodeKey,
  unsent = [],
  kept,
  machineName = "",
  client,
  link,
  commands,
  session,
  agent,
  providers,
  translationProviders = providers,
  limits,
  project,
  requests: all,
  prompts = [],
  usage,
  menu,
  open,
  onOpened,
  reach,
  shares,
  reviews,
  machine,
  ownKey = "",
}: Props) {
  const routerNode = useContext(BridgeNodes).nodes.find(
    (n) => n.entry.key === nodeKey || n.client === client,
  )?.entry.node;
  const router = useSessionRouter(
    client,
    routerNode,
    session,
    (agent?.providerDialects.length ?? 0) > 0,
  );
  const commandRows = useCollection(client, AGENT_COMMANDS, nodeKey);
  const processRows = useCollection(client, PROCESSES);
  const now = useMinute();
  const temporary = useOwnTemporary(client, ownKey, now);
  const welcome = useHandoffWelcome();
  const [handingOff, setHandingOff] = useState(false);
  const commandRow = commandRows?.find((r) => r.id === session.id);
  const sessionCommands = useMemo(
    () => (commandRow ? decodeSessionCommands(commandRow.data) : undefined),
    [commandRow],
  );
  const [sharing, setSharing] = useState(false);
  const [scope, setScope] = useState<SelectionScope>({ kind: "whole" });
  const [selecting, setSelecting] = useState(false);
  const [fromOnly, setFromOnly] = useState(false);
  const [selection, setSelection] = useState<string[]>([]);
  const [selectionMode, setSelectionMode] = useState<"range" | "pick">("pick");
  const composer = useRef<SessionComposerHandle>(null);
  const transcriptRoot = useRef<HTMLDivElement>(null);
  // sends counts the messages this reader sent here.
  const [sends, setSends] = useState(0);
  const [permissionError, setPermissionError] = useState<string>();
  const permissionQueue = useRef<PermissionQueue | null>(null);
  if (!permissionQueue.current) {
    permissionQueue.current = new PermissionQueue(session.permissionRevision);
  }
  const modelGuard = useRef(new LatestGuard());
  const switchGuard = useRef(new AccountSwitchGuard());
  const exitPrivacyGuard = useRef(new LatestGuard());
  const memoryGuard = useRef(new LatestGuard());
  const sessionRef = useRef(session);
  sessionRef.current = session;
  useEffect(() => {
    permissionQueue.current?.sync(session.permissionRevision);
  }, [session.permissionRevision]);
  useEffect(() => {
    if (!session.id) return;
    const queue = permissionQueue.current;
    const mGuard = modelGuard.current;
    const sGuard = switchGuard.current;
    const eGuard = exitPrivacyGuard.current;
    const memGuard = memoryGuard.current;
    queue?.reset(sessionRef.current.permissionRevision);
    mGuard.reset();
    sGuard.reset();
    eGuard.reset();
    memGuard.reset();
    setPermissionError(undefined);
    setModelError(undefined);
    setSwitchingAccount(undefined);
    setForkError(undefined);
    setCompactError(undefined);
    return () => {
      queue?.invalidate();
      mGuard.reset();
      sGuard.reset();
      eGuard.reset();
      memGuard.reset();
    };
  }, [session.id]);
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
              : result.message
                ? t("command.rejected", { message: result.message })
                : t("guest.saveFailed"),
          );
          return;
        }
        setPermissionError(undefined);
        if (
          commandsWaitForNextMessage(
            agentId,
            result.level,
            sessionRef.current.state === SessionState.RUNNING,
          )
        )
          toast.add({ title: t("permission.nextMessage") });
      },
    );
  };
  const setExitPrivacy = async (exitPrivacy: string) => {
    const seq = exitPrivacyGuard.current.next();
    try {
      const out = await commands.updateSession(session.id, { exitPrivacy });
      if (!exitPrivacyGuard.current.isCurrent(seq)) return;
      if (!out.accepted)
        toast.add({ title: privateText(t("command.rejected", { message: out.message })) });
    } catch (error) {
      if (!exitPrivacyGuard.current.isCurrent(seq)) return;
      toast.add({
        title: privateText(
          t("command.rejected", {
            message: error instanceof Error ? error.message : String(error),
          }),
        ),
      });
    }
  };
  const setMemory = async (claudeAutoMemory: string) => {
    const seq = memoryGuard.current.next();
    try {
      const out = await commands.updateSession(session.id, { claudeAutoMemory });
      if (!memoryGuard.current.isCurrent(seq)) return;
      if (!out.accepted)
        toast.add({ title: privateText(t("command.rejected", { message: out.message })) });
    } catch (error) {
      if (!memoryGuard.current.isCurrent(seq)) return;
      toast.add({
        title: privateText(
          t("command.rejected", {
            message: error instanceof Error ? error.message : String(error),
          }),
        ),
      });
    }
  };
  const masked = useMasking();
  const [modelOpen, setModelOpen] = useState(false);
  const [modelError, setModelError] = useState<string>();
  const [switchingAccount, setSwitchingAccount] = useState<string>();
  const setModel = useCallback(
    async (choice: ModelChange) => {
      if (switchGuard.current.switching) return;
      const targetProvider = "provider" in choice ? choice.provider : undefined;
      const isAccountSwitch =
        targetProvider !== undefined &&
        targetProvider !== session.provider &&
        Boolean(agent?.agentAccounts) &&
        (session.native !== "" || session.turns > 0n);
      let switchId: number | undefined;
      if (isAccountSwitch) {
        const label =
          targetProvider === ""
            ? t("model.own", { agent: agent?.name ?? session.agent })
            : providers.find((p) => p.id === targetProvider)?.name || t("model.unknownProvider");
        switchId = switchGuard.current.begin(label);
        if (switchId === undefined) return;
        setSwitchingAccount(label);
        setModelError(undefined);
      }
      const seq = modelGuard.current.next();
      try {
        const out = await commands.updateSession(session.id, choice);
        if (!modelGuard.current.isCurrent(seq)) return;
        setModelError(out.accepted ? undefined : out.message);
      } catch (error) {
        if (!modelGuard.current.isCurrent(seq)) return;
        setModelError(error instanceof Error ? error.message : String(error));
      } finally {
        if (switchId !== undefined && switchGuard.current.finish(switchId)) {
          setSwitchingAccount(undefined);
        }
      }
    },
    [
      agent?.agentAccounts,
      agent?.name,
      commands,
      providers,
      session.agent,
      session.id,
      session.native,
      session.provider,
      session.turns,
    ],
  );
  const [forkError, setForkError] = useState<string>();
  // fork starts a copy of the conversation through the item at, with its
  // settings, and opens it.
  const forkNow = async (at: string) => {
    const id = newId();
    const out = await commands.forkSession(id, session.id, at, {
      permission: session.permission,
      provider: session.provider,
      model: session.model,
      effort: session.effort,
    });
    if (!out.accepted) {
      setForkError(out.message);
      return;
    }
    setForkError(undefined);
    navigate({ kind: "conversation", id, ...(routeNode ? { node: routeNode } : {}) });
  };
  // fork is forkNow as it stands, the same function across renders so
  // rows need not render again for it.
  const forkRef = useRef(forkNow);
  forkRef.current = forkNow;
  const fork = useCallback((at: string) => forkRef.current(at), []);
  // editing is the sent or queued message being edited in the composer.
  const [editing, setEditing] = useState<
    { kind: "sent"; at: string; turn: string } | { kind: "queued"; id: bigint }
  >();
  const queuedEditRef = useRef<ReturnType<typeof createQueuedEditGuard> | null>(null);
  queuedEditRef.current ??= createQueuedEditGuard();
  const queuedEdit = queuedEditRef.current;
  const [compactError, setCompactError] = useState<string>();
  const compact = async () => {
    const out = await commands.compact(session.id);
    setCompactError(out.accepted ? undefined : out.message);
  };
  const applyFailure = permissionApplyFailure(session);
  const applyError = applyFailure
    ? applyFailure.activeLevel
      ? t("permission.failedKeeping", {
          level: agent ? levelName(agent, applyFailure.activeLevel) : applyFailure.activeLevel,
          error: applyFailure.error,
        })
      : t("permission.failed", { error: applyFailure.error })
    : "";
  const turnRows = useCollection(client, turnsCollection(session.id), nodeKey) ?? noRows;
  const { records, isRewound } = useMemo(() => turnRecords(turnRows), [turnRows]);
  const {
    entries: logEntries,
    base,
    epoch,
    loadEarlier,
    loading,
    arrived,
    behind,
  } = useLog(client, transcriptLog(session.id), {
    starts: startsTurn,
    // A fork or rewind can still be reading its original log after the
    // native id changes. Its retained prefix may end in the fragment.
    deferPartial: (epoch) => !session.forkAt || (!!session.native && !isRewound(epoch)),
    ...(nodeKey && { keep: `${nodeKey}/${transcriptLog(session.id)}` }),
    opening: () => openingPlace(client, session.id, openingBytes),
    earlier: (epoch, before) => earlierCount(client, session.id, epoch, before, openingBytes),
  });
  const live = useLiveItems(client, session.id);
  const queue = useSessionQueue(client, session.id, nodeKey);
  const nameVia = useNameVia(nodeKey, session.agent);
  const rewoundLog = isRewound(epoch);
  const decoded = useMemo(() => logEntries.map(decodeItem), [logEntries]);
  const { native, forkFrom, forkAt, rewinds } = session;
  const items = useMemo(
    () => keptByFork(decoded, { native, forkFrom, forkAt, rewinds }, rewoundLog),
    [decoded, native, forkFrom, forkAt, rewinds, rewoundLog],
  );
  const shownBefore = useRef<Row[]>([]);
  const shown = useMemo(() => {
    const transcript = items;
    const starting = shownStarting(queue.starting, records);
    const streaming = live;
    const entries = conversation(
      transcript,
      streaming,
      starting?.text ?? "",
      runningTurnStart(session, records, base, epoch),
      (starting?.attachments ?? []).map((a) => a.name),
      turnPrompts(session, records, streaming, base, epoch, transcript),
      approvals(records, (a) => t("permission.autoApproved", { title: a.title || a.tool })),
    );
    // Rows a live update left as they were keep their identity, so only
    // the ones it changed render again.
    const next = keepRows(shownBefore.current, rows(entries, session, records, base, epoch));
    shownBefore.current = next;
    return next;
  }, [items, base, epoch, live, records, session, queue.starting]);
  const composerHistory = useMemo(
    () => sentMessageHistory(shown, undefined, queue.translations),
    [shown, queue.translations],
  );
  // openCall takes the reader to a tool call, opened: e.g. a subagent's,
  // whose details show what it did.
  const setFold = useSetFold();
  const scrollToRow = useRef<((row: string, part?: string) => void) | null>(null);
  const openCall = useCallback(
    (call: string) => {
      const place = callPlace(shown, call);
      if (!place) return;
      for (const key of place.folds) setFold(key, true);
      scrollToRow.current?.(place.row, place.part);
    },
    [shown, setFold],
  );
  const described = useRef({});
  described.current = {
    session: session.id,
    state: session.state,
    base,
    entries: logEntries.length,
    live: live.length,
    loading,
    rows: shown.length,
  };
  useEffect(() => describePage("conversation", () => described.current), []);
  const selected = useMemo(
    () => selectedIds(items, selection, selectionMode),
    [items, selection, selectionMode],
  );
  const sessionReviews = reviews
    .filter((r) => r.session === session.id)
    .sort((a, b) => Number(a.atMs - b.atMs));
  const review = sessionReviews[0];
  const selectionContext = useMemo(
    () => ({
      active: selecting,
      available: new Set(items.map((i) => i.id)),
      fromOnly,
      full: selectionMode === "pick" && selection.length >= 512,
      selected,
      ...(selectionMode === "range" && selected.length
        ? { first: selected[0]!, last: selected.at(-1)! }
        : {}),
      toggle: (id: string) => {
        if (fromOnly) {
          setScope({ kind: "from", id });
          setSelecting(false);
          setSharing(true);
        } else setSelection((ids) => toggleShareSelection(ids, id, selectionMode));
      },
      start: (id: string) => {
        setSelecting(true);
        setFromOnly(false);
        setSelection([id]);
      },
      from: (id: string) => {
        setScope({ kind: "from", id });
        setSharing(true);
        setSelecting(false);
      },
    }),
    [selecting, items, fromOnly, selectionMode, selection.length, selected],
  );
  const since = useMemo(
    () => runningSince(session, records) ?? elsewhereSince(session),
    [session, records],
  );
  const requests = useMemo(
    () => all.filter((r) => r.sessionId === session.id && !r.answer),
    [all, session.id],
  );
  const current = shownFirst(requests);
  const [putAway, setPutAway] = useState<ReadonlySet<string>>(new Set());
  const offered = useMemo(
    () => shownLink(prompts, session.id, ownKey, putAway),
    [prompts, session.id, ownKey, putAway],
  );
  const asking = useMemo(() => new Set(requests.map((r) => r.call).filter(Boolean)), [requests]);
  // The questions set aside, by their request: new ones show.
  const [aside, setAside] = useState("");
  const notice = turnNotice(session);
  const note = sessionNote(session);
  const { page: changes, open: openChanges } = useChangesPage(client, session);
  const usageTitle = t("usage.title");
  const usageView = useMemo(
    () => usagePage(client, session.id, usageTitle),
    [client, session.id, usageTitle],
  );
  const usageShown = useOpenPages().has(usageView.id);
  const updatePage = useUpdatePage();
  useEffect(() => {
    if (usageShown) updatePage?.(usageView);
  }, [usageShown, usageView, updatePage]);
  usePanelPlaces(useMemo(() => [changes, usageView], [changes, usageView]));
  const show = useShow();
  const actions: Partial<Record<SessionAction, () => void>> = {
    ...(machine && !temporary && { handoff: () => setHandingOff(true) }),
    ...(!selecting && {
      share: () => {
        setScope({ kind: "whole" });
        setSharing(true);
      },
    }),
    ...(openChanges && { changes: openChanges }),
  };
  const asked =
    typeof open === "object"
      ? () => show?.(commandPage(session.id, open.task, open.title))
      : open && actions[open];
  useEffect(() => {
    if (!asked) return;
    asked();
    onOpened?.();
  }, [asked, onOpened]);
  const subagents = useMemo(() => ({ client, session: session.id }), [client, session.id]);
  const runningCalls = useMemo(() => session.background.map((b) => b.call), [session.background]);
  const taskIndex = useTasks(shown, runningCalls, session.asks);
  const work = useMemo(() => backgroundWork(session), [session]);
  const unwatch = async (id: string) => {
    try {
      const outcome = await commands.unwatch(session.id, id);
      if (outcome.accepted) return;
      toast.add({ title: privateText(t("command.rejected", { message: outcome.message })) });
    } catch (err) {
      toast.add({ title: privateText(t("command.rejected", { message: String(err) })) });
    }
  };
  const updates = useNodeUpdates();
  const nodeVersion = nodeKey ? updates[nodeKey]?.version : undefined;
  const nodeOS = machine?.os;
  const agentVersion = agent?.version;
  useEffect(() => {
    pageDiagnostics.conversation(session, records, usage, requests.length, loading, {
      nodeKey,
      requestId: current?.id,
      nodeOS,
      nodeVersion,
      agentVersion,
      behind,
      requestKind: current?.kind.case,
    });
  }, [
    nodeKey,
    current?.id,
    current?.kind.case,
    session,
    records,
    usage,
    requests.length,
    loading,
    nodeOS,
    nodeVersion,
    agentVersion,
    behind,
  ]);
  const last = shown.at(-1);
  // The user's messages that can be edited, taking the conversation back:
  // at rest, on its agent's own interface, with nothing waiting.
  const rewindable =
    !!agent?.fork &&
    session.state === SessionState.IDLE &&
    !session.elsewhere &&
    !session.removed &&
    session.background.length === 0 &&
    queue.entries.length === 0;
  const editable = useMemo(
    () =>
      new Set(
        rewindable
          ? shown.flatMap((r, i) =>
              r.kind === "user" && !r.entry.live && rewindPoint(shown, i, base) ? [r.entry.id] : [],
            )
          : [],
      ),
    [rewindable, shown, base],
  );
  const editNow = (id: string) => {
    if (!queuedEdit.canStart()) return;
    const i = shown.findIndex((r) => r.kind === "user" && r.entry.id === id);
    const point = rewindPoint(shown, i, base);
    const row = shown[i];
    if (!point || row?.kind !== "user") return;
    const sent = records.find((r) => r.id === point.turn)?.attachments ?? [];
    const original = outgoingCopy(queue.translations, row.entry.text, row.turn);
    setEditing({ kind: "sent", ...point });
    composer.current?.edit(
      original?.text ?? row.entry.text,
      sent.map(({ blob, name, at }, i) => ({ blob, name, at: original?.positions[i] ?? at })),
    );
  };
  const editRef = useRef(editNow);
  editRef.current = editNow;
  const edit = useCallback((id: string) => editRef.current(id), []);
  // rewound takes the conversation back for the edit being sent, if one is.
  const rewound = async (): Promise<CommandOutcome | undefined> => {
    if (editing?.kind !== "sent") return undefined;
    const out = await commands.rewind(session.id, editing.at, editing.turn);
    if (out.accepted) setEditing(undefined);
    return out.accepted ? undefined : out;
  };
  // Settle from durable Node outcomes, even after missing every queue update.
  const settled = useMemo(
    () => settledSentIds(queue.sent, kept?.sender ?? ""),
    [queue.sent, kept?.sender],
  );
  const pending = useMemo(
    () => pendingUnsent(unsent, session.id, settled),
    [unsent, session.id, settled],
  );
  useEffect(() => kept?.settle(session.id, queue.sent), [kept, session.id, queue.sent]);
  // Until the agent shows something of its turn.
  const working =
    session.state === SessionState.RUNNING &&
    requests.length === 0 &&
    !(last?.kind === "turn" && last.state === "running") &&
    !(last?.kind === "compaction" && last.entry.live);
  // A compaction says so until the agent shows its own.
  const summarizing = useMemo(() => compacting(session, records), [session, records]);

  // The draft stays while the conversation is away, and after a reload.
  const composerState = useComposerState(
    uploader(commands),
    undefined,
    machineName,
    nodeKey && `${nodeKey}/${session.id}`,
  );
  // If a queued message leaves the queue while it is being edited, promote the
  // edit into the shared composer draft so persistence and uploads stay intact.
  const { releaseEdit } = composerState;
  useEffect(() => {
    if (editing?.kind === "queued" && !queue.entries.some((q) => q.id === editing.id)) {
      releaseEdit();
      setEditing(undefined);
    }
  }, [editing, queue.entries, releaseEdit]);
  const ownModelUnavailable =
    !!agent?.ownOff && session.provider === "" && !session.elsewhere && !session.removed;
  const processRow = processRows?.find((r) => r.id === session.id);
  const process = processRow && decodeAgentProcess(processRow.data);
  const activeTurn =
    session.state === SessionState.RUNNING && session.turns > 0n
      ? records.find((r) => r.id === turnId(session.turns) && !r.outcome)
      : undefined;
  const elsewhere = session.elsewhere
    ? undefined
    : runningElsewhere(process, session.provider, activeTurn?.provider);
  const providerLabel = (id: string) =>
    id === ""
      ? t("model.own", { agent: agent?.name ?? session.agent })
      : providers.find((p) => p.id === id)?.name || t("model.unknownProvider");
  const earlier = !session.elsewhere && queue.waitingForEarlierWork;
  const stillOn = process?.provider === undefined ? undefined : providerLabel(process.provider);
  const pendingPermission = pendingPermissionNotice(session);
  const pendingChoice = hasPendingModelOrEffort(session, activeTurn);
  const midTurnText = [
    elsewhere
      ? t(earlier ? "session.waitingElsewhere" : "session.runningElsewhere", {
          chosen: providerLabel(session.provider),
          running: providerLabel(elsewhere.running),
        })
      : earlier
        ? t("session.waitingEarlier")
        : "",
    pendingPermission
      ? t("permission.runningElsewhere", {
          chosen: agent ? levelName(agent, pendingPermission.chosen) : pendingPermission.chosen,
          running: agent ? levelName(agent, pendingPermission.running) : pendingPermission.running,
        })
      : "",
    pendingChoice ? t("session.modelNextTurn") : "",
  ]
    .filter(Boolean)
    .join(" ");
  const composerNotice = joinNotices({
    permissionError,
    applyError,
    modelError: modelError ? t("command.rejected", { message: modelError }) : "",
    forkError: forkError ? t("command.rejected", { message: forkError }) : "",
    compactError: compactError ? t("command.rejected", { message: compactError }) : "",
  });
  const aboveNodes: ReactNode[] = [];
  if (offered) {
    aboveNodes.push(
      <LinkPrompt
        key={offered.id}
        prompt={offered}
        ownKey={ownKey}
        client={client}
        onPutAway={() => setPutAway((s) => new Set(s).add(offered.id))}
      />,
    );
  }
  if (session.removed) {
    aboveNodes.push(
      <Badge key="removed" variant="outline">
        {t("removed.title")}
      </Badge>,
    );
  }
  if (ownModelUnavailable) {
    aboveNodes.push(
      <Alert key="own-off" variant="warning">
        <AlertDescription>{t("session.ownModelOff")}</AlertDescription>
        <AlertAction>
          <Button size="sm" variant="outline" onClick={() => setModelOpen(true)}>
            {t("model.chooseAnother")}
          </Button>
        </AlertAction>
      </Alert>,
    );
  }
  if (switchingAccount) {
    aboveNodes.push(
      <Alert key="switching-account" variant="info">
        <AlertDescription>{t("account.switching", { account: switchingAccount })}</AlertDescription>
      </Alert>,
    );
  }
  if (midTurnText) {
    aboveNodes.push(
      <Alert key="mid-turn" variant="info">
        <AlertDescription>{midTurnText}</AlertDescription>
        {(earlier || elsewhere?.carries) && (
          <AlertAction>
            <Button
              size="sm"
              variant="outline"
              onClick={() =>
                void commands
                  .stopSession(session.id)
                  .then((out) => setModelError(out.accepted ? undefined : out.message))
              }
            >
              {t("turn.stopEarlierWork")}
            </Button>
          </AlertAction>
        )}
      </Alert>,
    );
  }
  const above =
    aboveNodes.length === 0 ? undefined : aboveNodes.length === 1 ? (
      aboveNodes[0]
    ) : (
      <div className="flex flex-col gap-2">{aboveNodes}</div>
    );
  // composerBox is the session's message box: under the conversation
  // (main), or under an image over it, the same draft in both.
  const composerBox = (main: boolean) => (
    <SessionComposer
      {...(main
        ? {
            ref: composer,
            focusOnOpen: !open && !sharing && !handingOff && !selecting && !modelOpen,
          }
        : {})}
      state={composerState}
      history={composerHistory}
      addMenu={router.menu}
      suggestions={
        <>
          <CommandSuggestions
            commands={commandsFor(agent, sessionCommands, compactAction(session, agent).visible)}
          />
          <MentionSuggestions client={client} where={{ sessionId: session.id }} node={nodeKey} />
        </>
      }
      status={composerStatus(session)}
      canSend={(text, files) =>
        !switchingAccount && !ownModelUnavailable && canSend(session, text, files)
      }
      onSend={async (text, attachments, steer) => {
        const refused = await rewound();
        if (refused) return refused;
        setSends((n) => n + 1);
        return commands.send(session.id, text, attachments, steer);
      }}
      // Kept, a message goes at once with its files, uploaded after.
      {...(kept && {
        onSendFiles: async (text: string, files: MessageFile[], steer: boolean) => {
          const refused = await rewound();
          if (refused) return refused;
          setSends((n) => n + 1);
          return kept.sendMessage(session.id, text, files, steer);
        },
      })}
      {...(editing
        ? {
            editing:
              editing.kind === "queued"
                ? {
                    mode: "queued" as const,
                    onCancel: () => setEditing(undefined),
                    onSave: (text: string) =>
                      queuedEdit.save(commands, session.id, editing.id, text, (savedId) =>
                        setEditing((cur) =>
                          cur?.kind === "queued" && cur.id === savedId ? undefined : cur,
                        ),
                      ),
                  }
                : { onCancel: () => setEditing(undefined) },
          }
        : {})}
      upload={uploader(commands)}
      inlineFiles={agent?.inlineFiles ?? false}
      voice={client}
      {...(above ? { above } : {})}
      {...(session.elsewhere
        ? {}
        : {
            onStop: () => {
              if (canCancel(session)) void commands.cancel(session.id);
            },
          })}
      tools={
        <>
          <SessionTools
            modelOpen={modelOpen}
            onModelOpenChange={setModelOpen}
            canSwitchAccount={!temporary}
            switching={Boolean(switchingAccount)}
            node={nodeKey}
            agent={agent}
            providers={providers}
            limits={limits}
            choice={{
              provider: session.provider,
              model: session.model,
              effort: session.effort,
            }}
            onChoiceChange={(c) => void setModel(c)}
            level={session.permission}
            onLevelChange={(level) => void setPermission(level)}
            context={{ usage, session, onCompact: () => void compact() }}
          />
          {router.picker}
        </>
      }
      notice={privateText(composerNotice, masked)}
      {...(review
        ? {
            request: <ReviewRequest key={review.id} review={review} client={client} />,
            requestStatus: t("sharing.reviewStatus"),
          }
        : session.elsewhere && !current
          ? {
              request: (
                <ElsewhereTakeOver
                  elsewhere={session.elsewhere}
                  onTakeOver={() => commands.takeOver(session.id)}
                />
              ),
            }
          : current
            ? {
                request:
                  current.kind.case === "questions" ? (
                    <QuestionsRequest key={current.id} request={current} commands={commands} />
                  ) : current.kind.case === "start" ? (
                    <StartRequests
                      key={current.id}
                      requests={requests.filter((r) => r.kind.case === "start")}
                      commands={commands}
                    />
                  ) : current.kind.case === "permission" ? (
                    <PermissionRequest key={current.id} request={current} commands={commands} />
                  ) : current.kind.case === "secret" ? (
                    <SecretRequest
                      key={current.id}
                      request={current}
                      commands={commands}
                      client={client}
                    />
                  ) : (
                    <UnknownRequest />
                  ),
                requestStatus: requestsStatus(requests),
              }
            : {})}
      {...(!review && current?.kind.case === "questions"
        ? {
            aside: aside === current.id,
            onAsideChange: (next: boolean) => setAside(next ? current.id : ""),
          }
        : {})}
    />
  );
  if (masked) {
    return (
      <>
        <AgentAppHeader title={<MaskedText value={sessionTitle(session)} />} />
        <EmptyNote label="***" />
      </>
    );
  }
  const conversationView = (
    <NameVia value={nameVia}>
      <MentionHere value={nodeKey}>
        <AgentAppHeader
          title={<MaskedText value={sessionTitle(session)} />}
          actions={
            <>
              {/* Out of reach, the sidebar says so; this says only a catch-up. */}
              {behind && link === undefined && logEntries.length > 0 && <CatchingUp />}
              {!temporary && !agent?.terminal && (
                <TranslationButton
                  client={client}
                  session={session.id}
                  current={queue.translation}
                  providers={translationProviders}
                  preferred={session.provider}
                />
              )}
              {queue.flow.length > 0 && (
                <FlowProgressButton
                  loadEarlier={loadEarlier}
                  loading={loading}
                  queue={queue}
                  records={records}
                  items={items}
                  base={base}
                  epoch={epoch}
                  idle={session.state === SessionState.IDLE}
                  resume={(entry, decision) => commands.unqueue(session.id, entry, true, decision)}
                  waitingTurn={requests.length > 0 ? turnId(session.turns) : ""}
                />
              )}
              {session.unlisted && agent && !agent.terminal && (
                <UnarchiveButton
                  title={sessionTitle(session)}
                  commands={commands}
                  session={session.id}
                />
              )}
              <BackgroundWorkButton
                work={work}
                watches={session.watches}
                onUnwatch={unwatch}
                onSubagent={openCall}
                onCommand={
                  show &&
                  ((item) => item.task && show(commandPage(session.id, item.task, item.title)))
                }
              />
              <AgentAppPanelTrigger />
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      className="relative touch-target"
                      aria-label={t("session.menu")}
                    />
                  }
                >
                  <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" sheetTitle={sessionTitle(session)}>
                  {session.agent === "claude" &&
                    agent?.sessionCapabilities?.claudeAutoMemory &&
                    !session.nativeTerminal && (
                      <ClaudeMemoryMenu value={session.claudeAutoMemory} onChange={setMemory} />
                    )}
                  {!session.nativeTerminal && (
                    <DropdownMenuSub>
                      <DropdownMenuSubTrigger>{t("session.exitPrivacy")}</DropdownMenuSubTrigger>
                      <DropdownMenuSubContent sheetTitle={t("session.exitPrivacy")}>
                        <DropdownMenuRadioGroup
                          value={session.exitPrivacy || "off"}
                          onValueChange={(value) => setExitPrivacy(value === "off" ? "" : value)}
                        >
                          {(
                            ["off", "private", "sealed", "private-strict", "sealed-strict"] as const
                          ).map((value) => (
                            <DropdownMenuRadioItem key={value} value={value}>
                              {t(`session.exitPrivacy.${value}`)}
                            </DropdownMenuRadioItem>
                          ))}
                        </DropdownMenuRadioGroup>
                      </DropdownMenuSubContent>
                    </DropdownMenuSub>
                  )}
                  <DropdownMenuItem
                    onClick={() =>
                      navigate({
                        kind: "conversation",
                        id: session.id,
                        find: "",
                        ...(routeNode ? { node: routeNode } : {}),
                      })
                    }
                  >
                    {t("find.label")}
                  </DropdownMenuItem>
                  <SessionMenuItems
                    session={session}
                    agent={agent}
                    node={node}
                    process={
                      agent?.processes ? (
                        <ProcessLabel client={client} session={session.id} />
                      ) : undefined
                    }
                    onAction={actions}
                    onCompact={() => void compact()}
                    more={menu}
                  />
                </DropdownMenuContent>
              </DropdownMenu>
            </>
          }
          {...(project
            ? {
                project,
                projectHref: routeHref({
                  kind: "project",
                  path: project.path,
                  ...(routeNode ? { node: routeNode } : {}),
                }),
              }
            : {})}
        />
        {machine && (
          <HandoffDialog
            open={handingOff}
            onOpenChange={setHandingOff}
            client={client}
            session={session.id}
            machine={machine}
          />
        )}
        {welcome && temporary && <HandoffWelcome device={temporary} machine={machine} />}
        <ShareDialog
          open={sharing}
          onOpenChange={setSharing}
          client={client}
          session={session.id}
          title={sessionTitle(session)}
          reach={reach}
          shares={shares.filter((s) => s.session === session.id)}
          items={items}
          scope={scope}
          onSelect={(kind) => {
            setSelecting(true);
            setFromOnly(kind === "from");
            if (kind !== "from") setSelectionMode(kind);
            setSelection([]);
          }}
        />
        <ShareSelectionContext value={selectionContext}>
          <ImageOverlay rows={shown} dock={agent?.terminal ? null : composerBox(false)}>
            <div ref={transcriptRoot} className="relative flex min-h-0 flex-1 flex-col">
              {epoch.length === 0 ? (
                <TranscriptLoading
                  client={client}
                  session={session.id}
                  arrived={arrived}
                  // Out of reach, it waits for its machine rather than loads.
                  label={
                    link === undefined
                      ? t("session.loading")
                      : t("session.waiting", { name: machineName })
                  }
                />
              ) : (
                <TranscriptReading client={client} session={session.id} />
              )}
              <CommandFollowers client={client} session={session.id} />
              <SubagentsContext value={subagents}>
                <TasksContext value={taskIndex}>
                  <MessageScrollerProvider autoScroll>
                    <TranscriptFind
                      rows={shown}
                      container={transcriptRoot}
                      client={client}
                      session={session.id}
                      base={base}
                      epoch={epoch}
                      head={base + BigInt(logEntries.length)}
                      live={live}
                      loading={loading}
                      loadEarlier={loadEarlier}
                    />
                    <EndOnSend last={lastUser(shown)} sends={sends} />
                    <ScrollHandle into={scrollToRow} />
                    <MessageScroller className="min-h-0 flex-1">
                      <MessageScrollerViewport
                        aria-label={t("session.conversation")}
                        lang={contentLang}
                        className="overflow-x-hidden"
                      >
                        <AgentAppColumn render={<MessageScrollerContent />} className="py-4">
                          {shown.map((row) => (
                            <ConversationRow
                              key={row.kind === "turn" ? row.id : row.entry.id}
                              row={row}
                              last={row === last}
                              asking={row === last ? asking : noAsks}
                              since={row === last ? since : undefined}
                              connection={row === last ? link : undefined}
                              // A conversation its agent has yet to write down
                              // has nothing to copy.
                              onFork={agent?.fork && session.native ? fork : undefined}
                              onEdit={
                                row.kind === "user" && editable.has(row.entry.id) ? edit : undefined
                              }
                            />
                          ))}
                          {pending.map((u) => (
                            <MessageScrollerItem key={u.id} messageId={`unsent:${u.id}`}>
                              <PendingMessage
                                unsent={u}
                                waiting={link !== undefined ? machineName : undefined}
                                {...(kept && {
                                  onEdit: () => {
                                    kept.remove(u.id);
                                    composer.current?.load(u.text, u.attachments, u.waiting);
                                  },
                                })}
                              />
                            </MessageScrollerItem>
                          ))}
                          {queue.steering.map(
                            (entry) =>
                              entry.translation && (
                                <MessageScrollerItem key={entry.translation.attempt}>
                                  <TranslationState
                                    key={entry.translation.attempt}
                                    client={client}
                                    session={session.id}
                                    commands={commands}
                                    onLoad={(text, attachments) =>
                                      composer.current?.load(text, attachments)
                                    }
                                    entry={entry}
                                    showText
                                  />
                                </MessageScrollerItem>
                              ),
                          )}
                          {queue.translations
                            .filter((v) => v.uncertain || v.delivering)
                            .map((v) => (
                              <MessageScrollerItem key={`unconfirmed:${v.entry}`}>
                                <DeliveryNotice client={client} session={session.id} copy={v} />
                              </MessageScrollerItem>
                            ))}
                          {sessionReviews.map((review) => (
                            <MessageScrollerItem
                              key={`review:${review.id}`}
                              messageId={`review:${review.id}`}
                            >
                              <ReviewWaiting review={review} />
                            </MessageScrollerItem>
                          ))}
                          {current && (
                            <MessageScrollerItem key={current.id} messageId={current.id}>
                              <RequestWaiting request={current} />
                            </MessageScrollerItem>
                          )}
                          {queue.starting?.translation ? (
                            <MessageScrollerItem>
                              <TranslationState
                                key={queue.starting.translation.attempt}
                                client={client}
                                session={session.id}
                                commands={commands}
                                onLoad={(text, attachments) =>
                                  composer.current?.load(text, attachments)
                                }
                                entry={queue.starting}
                              />
                            </MessageScrollerItem>
                          ) : (
                            (working || (session.retry && !session.retry.limit)) && (
                              <MessageScrollerItem>
                                {queue.waitingForMemory ? (
                                  <Marker role="status">
                                    <MarkerContent>{t("resources.waiting")}</MarkerContent>
                                  </Marker>
                                ) : summarizing ? (
                                  <MessageDivider running>{t("compaction.running")}</MessageDivider>
                                ) : (
                                  <PendingTurn since={since} />
                                )}
                              </MessageScrollerItem>
                            )
                          )}
                          {session.exitSwapWarning && (
                            <MessageScrollerItem>
                              <Marker role="status">
                                <MarkerContent>{t("session.exitSwapWarning")}</MarkerContent>
                              </Marker>
                            </MessageScrollerItem>
                          )}
                          {session.retry?.limit && (
                            <MessageScrollerItem>
                              <Marker role="status">
                                <MarkerContent>
                                  {t("session.limitResume", {
                                    at: moment(Number(session.retry.atMs)),
                                  })}
                                </MarkerContent>
                              </Marker>
                            </MessageScrollerItem>
                          )}
                          {session.quietSinceMs !== 0n && session.state !== SessionState.IDLE && (
                            <MessageScrollerItem>
                              <Marker role="status">
                                <MarkerContent>
                                  {t("session.quiet", {
                                    since: clock(Number(session.quietSinceMs)),
                                    stop: clock(Number(session.stopAtMs)),
                                  })}
                                </MarkerContent>
                              </Marker>
                            </MessageScrollerItem>
                          )}
                          {notice && (
                            <MessageScrollerItem>
                              {notice.failed ? (
                                <TurnFailure
                                  outcome={session.lastTurn!}
                                  via={nameVia(
                                    records.find((r) => r.id === turnId(session.turns))?.via,
                                  )}
                                  title={t(notice.key)}
                                  onChooseModel={() => setModelOpen(true)}
                                  onResumeAtReset={() =>
                                    void commands
                                      .resumeAtReset(session.id, t("turn.resumeText"))
                                      .then((out) =>
                                        setModelError(out.accepted ? undefined : out.message),
                                      )
                                  }
                                  onStop={() =>
                                    void commands
                                      .stopSession(session.id)
                                      .then((out) =>
                                        setModelError(out.accepted ? undefined : out.message),
                                      )
                                  }
                                />
                              ) : (
                                <Marker role="status">
                                  <MarkerContent>{t(notice.key)}</MarkerContent>
                                </Marker>
                              )}
                            </MessageScrollerItem>
                          )}
                          {note && (
                            <MessageScrollerItem>
                              <NodeNote note={note} />
                            </MessageScrollerItem>
                          )}
                        </AgentAppColumn>
                      </MessageScrollerViewport>
                      {base > 0n && (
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
                        summary={scrollerSummary(
                          queue.entries.length,
                          requests.reduce(
                            (n, r) =>
                              n + (r.kind.case === "questions" ? r.kind.value.questions.length : 0),
                            0,
                          ),
                          requests.filter((r) => r.kind.case === "permission").length,
                        )}
                        labels={
                          {
                            scrollToEnd: t("scroller.end"),
                            scrollToStart: t("scroller.start"),
                          } satisfies MessageScrollerButtonLabels
                        }
                      />
                    </MessageScroller>
                  </MessageScrollerProvider>
                </TasksContext>
              </SubagentsContext>
              {selecting && fromOnly && (
                <AgentAppDock>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-sm">{t("guest.from")}</span>
                    <Button variant="ghost" size="sm" onClick={() => setSelecting(false)}>
                      {t("dialog.cancel")}
                    </Button>
                  </div>
                </AgentAppDock>
              )}
              {selecting && !fromOnly && (
                <ShareSelectionBar
                  count={selected.length}
                  mode={selectionMode}
                  onMode={(mode) => {
                    setSelection(
                      mode === "pick"
                        ? selected
                        : selected.length > 1
                          ? [selected[0]!, selected.at(-1)!]
                          : selected,
                    );
                    setSelectionMode(mode);
                  }}
                  onCancel={() => setSelecting(false)}
                  onShare={() => {
                    setScope({ kind: selectionMode, ids: selected });
                    setSharing(true);
                  }}
                />
              )}
              <AgentAppDock {...(selecting ? { className: "hidden" } : {})}>
                {kept && (
                  <UnsentMessages
                    session={session.id}
                    machine={machineName}
                    unsent={unsent}
                    canEdit={editing?.kind !== "queued"}
                    onSend={(id) => kept.send(id)}
                    onRemove={(id) => kept.remove(id)}
                    onLoad={(text, attachments, waiting) =>
                      composer.current?.load(text, attachments, waiting)
                    }
                  />
                )}
                {(notice?.failed ||
                  (session.state === SessionState.IDLE &&
                    session.turns > 0n &&
                    epoch.length > 0 &&
                    !shown.length &&
                    !behind &&
                    !current &&
                    !pending.length)) && (
                  <div className="flex justify-center pb-2">
                    <DiagnosticsButton />
                  </div>
                )}
                <QueuedMessages
                  client={client}
                  canSteer={queue.entries.some((entry) => !entry.flowStep)}
                  session={session}
                  queue={queue.entries}
                  commands={commands}
                  editing={editing?.kind === "queued" ? String(editing.id) : null}
                  {...(earlier
                    ? {
                        waitingFor: stillOn
                          ? t("queue.waitingEarlierOn", { running: stillOn })
                          : t("queue.waitingEarlier"),
                      }
                    : {})}
                  onLoad={(text, attachments) => composer.current?.load(text, attachments)}
                  onEdit={(message) => {
                    if (!queuedEdit.canStart()) return;
                    if (message.command?.kind.case === "compact") {
                      void unqueueForEdit(commands, session.id, message, (text, attachments) =>
                        composer.current?.load(text, attachments),
                      );
                      return;
                    }
                    setEditing({ kind: "queued", id: message.id });
                    composer.current?.edit(message.text, []);
                  }}
                  onCancelEdit={() => {
                    if (!queuedEdit.canStart()) return;
                    composer.current?.cancelEdit();
                    setEditing(undefined);
                  }}
                />
                {!agent?.terminal && composerBox(true)}
              </AgentAppDock>
            </div>
          </ImageOverlay>
        </ShareSelectionContext>
      </MentionHere>
    </NameVia>
  );
  return (
    <TranslationView settings={queue.translation} copies={queue.translations}>
      {conversationView}
    </TranslationView>
  );
}

// openingBytes is about how much of a conversation's latest items opens
// it, and how much more each read back brings: a screen or so, however
// many items that is.
const openingBytes = 256 << 10;

// clock words a time of day, as the reader's locale does.
const clock = (ms: number) =>
  new Intl.DateTimeFormat(getMessageLocale(), { hour: "numeric", minute: "2-digit" }).format(ms);

// ConversationRow is one row of the conversation. It renders again only
// when its own props change: a live update changes the live turn's row.
const ConversationRow = memo(function ConversationRow({
  row,
  last,
  asking,
  since,
  connection,
  onFork,
  onEdit,
}: {
  row: Row;
  last: boolean;
  asking: ReadonlySet<string>;
  since: number | undefined;
  connection: LinkLoss | undefined;
  onFork: ((at: string) => void) | undefined;
  onEdit: ((id: string) => void) | undefined;
}) {
  useMessages();
  const id = row.kind === "turn" ? row.id : row.entry.id;
  return (
    <MessageScrollerItem messageId={id}>
      {row.kind === "user" ? (
        <UserMessage turn={row.turn} entry={row.entry} {...(onEdit ? { onEdit } : {})} />
      ) : row.kind === "compaction" ? (
        <Compaction entry={row.entry} />
      ) : (
        <TurnView
          row={row}
          asking={asking}
          last={last}
          since={since}
          connection={connection}
          {...(onFork ? { onFork } : {})}
        />
      )}
    </MessageScrollerItem>
  );
});

// useNameVia names where the turns of a conversation on the Node of
// nodeKey, with agent, sent their model requests, by the Network's
// machines as this device knows them.
function useNameVia(nodeKey: string | undefined, agent: string) {
  const { nodes, models } = useContext(BridgeNodes);
  return useMemo(() => {
    const here = nodes.find((n) => n.entry.key === nodeKey)?.entry.node ?? "";
    const machines = nodes.flatMap(({ entry }) =>
      entry.node
        ? [
            {
              node: entry.node,
              name: entry.name,
              agents: models.get(entry.key)?.agents ?? [],
              providers: models.get(entry.key)?.providers ?? [],
            },
          ]
        : [],
    );
    return (via: Parameters<typeof viaName>[0]) => viaName(via, { node: here, agent }, machines);
  }, [nodes, models, nodeKey, agent]);
}

const lastUser = (rows: Row[]) => rows.findLast((r) => r.kind === "user")?.entry.id;

// ScrollHandle lets what is outside the conversation's scroller take the
// reader to a row of it.
function ScrollHandle({
  into,
}: {
  into: { current: ((row: string, part?: string) => void) | null };
}) {
  const { scrollToMessage } = useMessageScroller();
  useEffect(() => {
    into.current = (row, part) =>
      void scrollToMessage(
        row,
        part !== undefined ? { behavior: "smooth", part } : { behavior: "auto" },
      );
    return () => {
      into.current = null;
    };
  }, [into, scrollToMessage]);
  return null;
}

// EndOnSend goes to the end when the message this reader sent comes in,
// from wherever they were, and follows the reply there; sends counts what
// they sent. Messages that load or come from elsewhere leave them where
// they are.
function EndOnSend({ last, sends }: { last: string | undefined; sends: number }) {
  const { scrollToEnd } = useMessageScroller();
  const [follow] = useState(() => new SentFollow(last));
  const counted = useRef(sends);
  useEffect(() => {
    if (sends !== counted.current) follow.sent();
    counted.current = sends;
    if (follow.arrived(last)) scrollToEnd({ behavior: "auto" });
  }, [follow, last, sends, scrollToEnd]);
  return null;
}
