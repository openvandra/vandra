import {
  type Attachment,
  type Item,
  type Request,
  type SentMessage,
  type Session,
  SessionState,
  type Turn,
  TurnStatus,
  type TurnVia,
} from "@vandra/app";
import {
  AgentRequest,
  AgentTurn,
  Button,
  MessageError,
  MessageScroller,
  MessageScrollerButton,
  type MessageScrollerRef,
  type MessageScrollerState,
  Text,
  UserMessage,
  UserMessageAction,
  UserMessageFooter,
  UserMessageText,
} from "agentui/native";
import { cleanup, computed, effect, signal, View, type ViewRef } from "nsh";
import type { A2uiTurnContext } from "../a2ui/A2uiTurnCard.tsx";
import { cardPrefix } from "../a2ui/receipt.ts";
import { A2uiReplyController, type A2uiSendFn } from "../a2ui/reply.ts";
import { answeredElsewhere } from "../a2ui/send.ts";
import {
  type CardCache,
  collectA2uiTranscript,
  needsEarlierCardHistory,
  type QueueEntry,
} from "../a2ui/transcript.ts";
import type { AttachmentDownloadState } from "../attachment-downloads.ts";
import { decideHistoryFill, startsAtTurnBoundary } from "../client/history-fill.ts";
import type { Unsent } from "../client/outbox.ts";
import { measured } from "../client/profile.ts";
import { readingTarget, type ScrollPosition } from "../client/session-cache.ts";
import { receivedEnvelope } from "../queue-message.ts";
import { CatchingUp } from "./CatchingUp.tsx";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { sharedText, t } from "./messages.ts";
import {
  type LayoutSize,
  type NearHandler,
  NearImages,
  nextLayoutSize,
} from "./NearTranscriptImages.tsx";
import { ReceivedMessage } from "./ReceivedMessage.tsx";
import { currentRequest, requestSummary } from "./requestWaiting.ts";
import { needsPendingTurn, type ProjectedRow, projectRows } from "./rowProjection.ts";
import type { ShownFile } from "./shownFiles.ts";
import { TranscriptAttachments } from "./TranscriptMedia.tsx";
import { TurnView } from "./TurnView.tsx";
import type { TranscriptMediaState } from "./transcriptMedia.ts";
import { failedTurn } from "./turnFailure.ts";
import { type KnownTurns, promptPlacements, turnBounds } from "./turnPrompts.ts";
import { turnRecordsForItems } from "./turnTiming.ts";

let nextScroller = 1;

function scrollerSummary(requests: readonly Request[]): string | undefined {
  const waiting = requests.filter((r) => !r.answer);
  const questions = waiting.reduce(
    (n, r) => n + (r.kind.case === "questions" ? r.kind.value.questions.length : 0),
    0,
  );
  const permissions = waiting.filter((r) => r.kind.case === "permission").length;
  const phrases: string[] = [];
  if (questions > 0)
    phrases.push(
      sharedText(questions === 1 ? "scroller.questionOne" : "scroller.questions").replace(
        "{n}",
        String(questions),
      ),
    );
  if (permissions > 0)
    phrases.push(
      sharedText(permissions === 1 ? "scroller.permissionOne" : "scroller.permissions").replace(
        "{n}",
        String(permissions),
      ),
    );
  return phrases.length
    ? phrases.reduce((before, after) =>
        sharedText("scroller.summary").replace("{before}", before).replace("{after}", after),
      )
    : undefined;
}

export type PendingMessageRow = {
  cardReply?: boolean;
  sentId?: string;
  key: string;
  text: string;
  attachments: readonly Attachment[];
  status: "sending" | "failed" | "uncertain";
  statusLabel: string;
  detail?: string;
  note?: string;
  localCard?: "pending" | "answered";
  onViewCard?: () => void;
  onRetry?: () => void;
  onCheck?: () => void;
  onPutBack?: () => void;
  onDismiss?: () => void;
};

const knownTurns = new Map<string, KnownTurns>();

export function SessionView(props: {
  items: Item[];
  sender?: string;
  pendingMessages?: readonly PendingMessageRow[];
  session?: Session;
  sessionId?: string;
  sessionKey?: string;
  savedScrollPosition?: ScrollPosition;
  onScrollPositionChange?: (position: ScrollPosition) => void;
  earlierTimeoutMs?: number;
  transcriptBase?: bigint;
  catchingUp?: boolean;
  liveIds?: readonly string[];
  attachments?: Readonly<Record<string, readonly Attachment[]>>;
  media?: TranscriptMediaState;
  mediaRevision?: () => unknown;
  onNearMedia?: NearHandler;
  onLoadMedia?: (blob: string) => void;
  onDownloadFile?: (file: ShownFile) => void;
  canDownloadFile?: (file: ShownFile) => boolean;
  onPreviewFile?: (file: ShownFile) => void;
  downloadState?: (blob: string) => AttachmentDownloadState;
  downloadBusy?: () => boolean;
  onClearDownloadError?: (blob: string) => void;
  modelName?: (id: string) => string;
  nameVia?: (via: TurnVia) => { short: string; full: string } | undefined;
  onFork?: (id: string) => void;
  forkableIds?: readonly string[];
  forkBusy?: (id: string) => boolean;
  onEdit?: (id: string) => void;
  onRetry?: (id: string) => void;
  onDelete?: (id: string) => void;
  canOpenMessageParty?: (uri: string) => boolean;
  onOpenMessageParty?: (uri: string) => void;
  onShowLocalPath?: (path: string) => void;
  editableIds?: readonly string[];
  retryableIds?: readonly string[];
  deletableIds?: readonly string[];
  turnRecords?: readonly Turn[];
  turnsReady?: boolean;
  itemOffsets?: ReadonlyMap<string, bigint>;
  transcriptEpoch?: Uint8Array;
  transcriptRevision?: number;
  selection?: {
    mode: "from" | "range" | "pick";
    selected: readonly string[];
    full: boolean;
    onToggle: (id: string) => void;
  };
  requests: Request[];
  running: boolean;
  runningSince?: number;
  connected: boolean;
  moreHistory: boolean;
  loadingHistory: boolean;
  historyLimited: boolean;
  onLoadEarlier: () => unknown;
  onFollowChange?: (atEnd: boolean) => void;
  a2uiMetrics?: { onRender: (id: string) => void; onParse: () => void };
  onDismissA2ui?: (id: string) => Promise<void>;
  a2uiReceipts?: readonly SentMessage[];
  a2uiQueue?: readonly QueueEntry[];
  a2uiOutbox?: readonly Unsent[];
  a2uiSendDisabled?: boolean;
  onA2uiReply?: A2uiSendFn;
  replyHistoryReady?: boolean;
  a2uiHint?: string;
}) {
  const sessionScope = computed(() => props.sessionKey ?? props.session?.id ?? "");
  let previousSession: string | undefined;
  let previous = new Map<string, ProjectedRow>();
  type Row = { id: string; projected?: ProjectedRow; prompt?: Turn };
  const placement = computed(() => {
    const matches = new Map<string, Turn>();
    const prompts =
      props.session && props.turnRecords && props.itemOffsets && props.transcriptEpoch
        ? promptPlacements(
            props.session,
            props.turnRecords,
            props.items,
            props.itemOffsets,
            props.transcriptBase ?? 0n,
            props.transcriptEpoch,
            matches,
          )
        : [];
    const visible = new Set<string>();
    for (const turn of [...matches.values(), ...prompts.map((p) => p.turn)]) {
      if (turn.sentId && turn.sender === props.sender) visible.add(turn.sentId);
    }
    return { matches, prompts, visible };
  });
  const unmatched = computed(() =>
    (props.pendingMessages ?? []).filter(
      (entry) =>
        !placement().visible.has(entry.key) &&
        !(entry.sentId && placement().visible.has(entry.sentId)),
    ),
  );
  const findBounds = turnBounds(knownTurns);
  const bounds = computed(() =>
    props.turnRecords && props.itemOffsets && props.transcriptEpoch
      ? findBounds(
          `${props.sessionKey ?? props.session?.id ?? ""}/${props.transcriptEpoch.join()}`,
          props.session?.turns ?? 0n,
          props.turnRecords,
          props.items,
          props.itemOffsets,
          props.transcriptBase ?? 0n,
          props.transcriptEpoch,
        )
      : undefined,
  );
  const rows = computed(() => {
    if (previousSession !== sessionScope()) {
      previous.clear();
      previousSession = sessionScope();
    }
    const { prompts } = placement();
    const next: Row[] = [];
    let from = 0;
    const append = (end: number) => {
      next.push(
        ...measured("projection", () =>
          projectRows(props.items.slice(from, end), props.requests, previous, bounds()?.starts),
        ).map((projected) => ({ id: projected.row.id, projected })),
      );
      from = end;
    };
    for (const prompt of prompts) {
      append(prompt.before);
      next.push({ id: `prompt:${prompt.turn.id}`, prompt: prompt.turn });
    }
    append(props.items.length);
    previous = new Map(
      next.flatMap((entry) => (entry.projected ? [[entry.id, entry.projected] as const] : [])),
    );
    return next;
  });
  const byId = computed(() => new Map(rows().map((entry) => [entry.id, entry])));
  const rowKeys = computed((prev: string[] | undefined): string[] => {
    const next = rows().map((entry) => entry.id);
    if (prev && prev.length === next.length && prev.every((id, i) => id === next[i])) {
      return prev;
    }
    return next;
  });
  const lastRowId = computed(() => rows().at(-1)?.id);
  const records = computed(() =>
    props.turnRecords && props.itemOffsets && props.transcriptEpoch
      ? turnRecordsForItems(props.turnRecords, props.itemOffsets, props.transcriptEpoch)
      : new Map(),
  );
  const request = () => currentRequest(props.requests);
  const failure = () => failedTurn(props.session, props.turnRecords ?? [], props.transcriptEpoch);
  const pending = () =>
    needsPendingTurn(
      props.running,
      rows().at(-1)?.projected?.row,
      props.requests,
      bounds()?.waiting,
    );
  const runningSince = () => {
    const elsewhere = props.session?.elsewhere;
    return (
      props.runningSince ??
      (elsewhere?.busy && elsewhere.sinceMs ? Number(elsewhere.sinceMs) : undefined)
    );
  };
  const pendingSince = () => {
    const since = runningSince();
    if (since !== undefined) return since;
    const user = rows().at(-1)?.projected?.row.user;
    if (!user) return undefined;
    const started = records().get(user.id)?.startedMs;
    return Number(started || user.atMs) || undefined;
  };
  const scroller = nextScroller++;
  const scrollerState = signal<MessageScrollerState | undefined>(undefined);
  let viewport: ViewRef | undefined;
  let scrollerRef: MessageScrollerRef | undefined;
  const summary = () => scrollerSummary(props.requests);
  const underfilled = signal(false);
  const inFlight = signal(false);
  const autoStopped = signal(false);
  const end: ScrollPosition = { atEnd: true };
  let intent = 0;
  let reading: ScrollPosition | undefined = props.savedScrollPosition ?? end;
  const scrolledUp = signal(!reading.atEnd);
  const remember = (at: ScrollPosition) => {
    reading = at;
    scrolledUp.set(!at.atEnd);
    props.onScrollPositionChange?.(at);
  };
  let fillGen = 0;
  let restoring: { target: ScrollPosition; intent: number } | undefined;
  let restoredStart: string | undefined;
  let reachedTail: number | undefined;
  let disposed = false;
  cleanup(() => {
    disposed = true;
    fillGen++;
    restoring = undefined;
  });
  const epochKey = (epoch?: Uint8Array) =>
    epoch?.length ? Array.from(epoch, (b) => b.toString(16).padStart(2, "0")).join("") : "";
  const scopeKey = computed(() => `${sessionScope()}\0${epochKey(props.transcriptEpoch)}`);
  // A partial reply can have a different first item after a cache round trip.
  const rowFor = (id: string) =>
    byId().get(id) ?? rows().find((r) => r.projected?.row.items.some((item) => item.id === id));
  let lastSession: string | undefined;
  const a2uiController = new A2uiReplyController();
  cleanup(() => a2uiController.dispose());
  const replyMode: A2uiTurnContext["replyMode"] = () =>
    !props.onA2uiReply ? "view" : props.replyHistoryReady === false ? "syncing" : "ready";
  let editScope = "";
  const cardCache: CardCache = new Map();
  const a2uiEntries = computed(() =>
    collectA2uiTranscript(props.items, props.turnRecords ?? [], props.a2uiQueue, {
      cache: cardCache,
      incomplete: replyMode() === "syncing",
      byItem: records(),
      liveMatches: placement().matches,
      offsets: props.itemOffsets,
      sent: props.a2uiReceipts,
      onParse: props.a2uiMetrics?.onParse,
    }),
  );
  effect(() => {
    const scope = scopeKey();
    if (scope !== editScope || replyMode() === "view") a2uiController.clearDrafts();
    editScope = scope;
    if (replyMode() !== "ready") return;
    const activeSessionId = props.sessionId ?? props.session?.id;
    const outbox = activeSessionId
      ? (props.a2uiOutbox ?? []).filter((row) => row.session === activeSessionId)
      : [];
    const history = a2uiEntries();
    a2uiController.syncDrafts(history, outbox);
    for (const entry of history.values()) {
      const key = `${scope}:${entry.cardKey}`;
      a2uiController.reconcile(key, Boolean(entry.answeredSummary), outbox, entry.cardKey);
    }
  });
  const mountedCards = new Set<string>();
  const visibleCards = new Set<string>();
  const pendingRevision = signal(0);
  let revision = 0;
  const refreshPending = () => {
    if (!disposed) pendingRevision.set(++revision);
  };
  cleanup(a2uiController.subscribe(refreshPending));
  const a2uiContext: A2uiTurnContext = {
    entryFor: (itemId) => a2uiEntries().get(itemId),
    onRender: props.a2uiMetrics?.onRender,
    controller: a2uiController,
    scroller,
    visible: (id, visible) => {
      if (visible === visibleCards.has(id)) return;
      if (visible) visibleCards.add(id);
      else visibleCards.delete(id);
      refreshPending();
    },
    mount: (id) => {
      mountedCards.add(id);
      // Match initiallyNear until the first native measurement. Otherwise
      // an on-screen rejection appears twice during the first layout.
      visibleCards.add(id);
      refreshPending();
      return () => {
        mountedCards.delete(id);
        visibleCards.delete(id);
        refreshPending();
      };
    },
    dismiss: async (id) => {
      if (!props.onDismissA2ui) throw new Error("Cannot remove this message.");
      await props.onDismissA2ui(id);
    },
    scopeKey,
    replyMode,
    sendDisabled: () => Boolean(props.a2uiSendDisabled),
    needsEarlier: (entry) => needsEarlierCardHistory(entry, props),
    hint: () => props.a2uiHint,
    sendReply: (text, sentId, replace, waiting) =>
      replyMode() === "ready" && props.onA2uiReply
        ? props.onA2uiReply(text, sentId, replace, waiting)
        : Promise.reject<never>(new Error("Replying is not allowed in view-only mode.")),
  };
  const messages = computed(() => {
    const pending = unmatched();
    if (!pending.length) return pending;
    pendingRevision();
    const cards = new Map(
      Array.from(a2uiEntries().values())
        .filter((e) => e.messages && !e.readOnly)
        .map((e) => [cardPrefix(e.cardKey), e]),
    );
    const result: PendingMessageRow[] = [];
    for (const row of pending) {
      const card = row.cardReply && row.sentId ? cards.get(row.sentId.slice(0, 8)) : undefined;
      if (
        row.localCard &&
        (row.localCard === "answered" ||
          (card?.answeredSummary && row.status !== "uncertain" && row.onDismiss))
      ) {
        result.push({
          ...row,
          status: "failed",
          statusLabel: answeredElsewhere,
          detail: undefined,
          note: undefined,
        });
        continue;
      }
      if (!card || card.answeredSummary || row.status === "uncertain") {
        result.push(row);
        continue;
      }
      const part = card.anchorItemId;
      const local = a2uiController.get(`${scopeKey()}:${card.cardKey}`);
      // Mounted includes overscan. A failure needs a route back even
      // when its turn still exists just outside the visible viewport.
      const jump = row.localCard || row.status === "failed";
      if (
        local &&
        local.sentId === row.sentId &&
        local.status !== "uncertain" &&
        (jump ? visibleCards : mountedCards).has(part)
      )
        continue;
      const target =
        jump &&
        !visibleCards.has(part) &&
        rows().find((r) => r.projected?.row.items.some((i) => i.id === part));
      result.push(
        target
          ? {
              ...row,
              onViewCard: () => {
                scrolledUp.set(true);
                scrollerRef?.scrollToMessage(target.id, { part });
              },
            }
          : row,
      );
    }
    return result;
  });
  let lastScope: string | undefined;
  let lastRevision: number | undefined;
  let lastBase: bigint | undefined;
  effect(() => {
    const scope = scopeKey();
    const revision = props.transcriptRevision ?? 0;
    const session = sessionScope();
    const switched = session !== lastSession;
    const changed = scope !== lastScope || revision !== lastRevision;
    const mounted = lastScope !== undefined;
    const base = props.transcriptBase;
    const prepended = lastBase !== undefined && base !== undefined && base < lastBase;
    lastBase = base;
    lastSession = session;
    lastScope = scope;
    lastRevision = revision;
    if (!mounted && reading && (reading.atEnd || (!reading.item && byId().has(reading.id)))) return;
    if (changed) {
      fillGen++;
      inFlight.set(false);
      autoStopped.set(false);
      underfilled.set(false);
      if (switched) {
        reading = props.savedScrollPosition ?? end;
        scrolledUp.set(!reading.atEnd);
      }
    }
    if (!reading || (!changed && !restoring && !(prepended && !reading.atEnd && reading.item)))
      return;
    // A revision may arrive before its rows. Replace even a waiting request.
    const request = { target: reading, intent };
    restoredStart = undefined;
    reachedTail = undefined;
    restoring = request;
    const { target } = request;
    if (!target.atEnd && props.catchingUp && !readingTarget(target, rowFor)) return;
    queueMicrotask(() => {
      if (restoring !== request || request.intent !== intent) return;
      const found = readingTarget(target, rowFor);
      if (!target.atEnd && !found && props.catchingUp) return;
      restoring = undefined;
      if (!target.atEnd && found) {
        const { row, item } = found;
        const position = { id: row.id, offset: target.offset, intent: request.intent };
        if (item && target.itemId) {
          const owner = row.projected?.partOwners?.get(item.id) ?? item.id;
          const part = owner === target.itemId ? item : { id: target.itemId, offset: 0 };
          remember({ ...target, id: row.id, item: part });
          scrollerRef?.restoreItem(position, part, target.itemId);
        } else {
          remember({ atEnd: false, id: row.id, offset: target.offset });
          if (switched && row.id === rowKeys()[0] && target.offset === 0) restoredStart = row.id;
          scrollerRef?.restore(position);
        }
        return;
      }
      remember(end);
      scrollerRef?.followEnd(request.intent);
    });
  });
  let wasConnected = props.connected;
  effect(() => {
    const now = props.connected;
    if (wasConnected && !now) {
      fillGen++;
      inFlight.set(false);
    }
    wasConnected = now;
  });
  const triggerEarlier = (manual: boolean) => {
    if (
      disposed ||
      inFlight() ||
      props.loadingHistory ||
      !props.connected ||
      !props.moreHistory ||
      props.historyLimited
    )
      return;
    const gen = fillGen;
    const started = intent;
    const baseBefore = props.transcriptBase;
    const lenBefore = props.items.length;
    const timeoutMs = props.earlierTimeoutMs ?? 20_000;
    inFlight.set(true);
    let timer: ReturnType<typeof setTimeout> | undefined;
    const work = Promise.resolve().then(() => {
      if (disposed || gen !== fillGen) return undefined;
      return props.onLoadEarlier();
    });
    const guarded =
      timeoutMs > 0 && Number.isFinite(timeoutMs)
        ? Promise.race([
            work,
            new Promise<never>((_, reject) => {
              timer = setTimeout(
                () => reject(new Error("Timed out loading earlier messages.")),
                timeoutMs,
              );
            }),
          ])
        : work;
    guarded.then(
      (result) => {
        clearTimeout(timer);
        if (disposed || gen !== fillGen) return;
        const progressed =
          result === true ||
          (result === undefined &&
            (!props.moreHistory ||
              props.transcriptBase !== baseBefore ||
              props.items.length !== lenBefore));
        if (manual) {
          if (progressed) autoStopped.set(false);
        } else if (!progressed && props.connected) {
          autoStopped.set(true);
        }
        inFlight.set(false);
        if (progressed && !manual && started === intent && !scrolledUp()) {
          scrollerRef?.followEnd(started);
        }
      },
      () => {
        clearTimeout(timer);
        if (disposed || gen !== fillGen) return;
        if (!manual && props.connected) autoStopped.set(true);
        inFlight.set(false);
      },
    );
  };
  const loadingEarlier = () => props.loadingHistory || inFlight();
  let lastPendingCount = 0;
  effect(() => {
    const count = messages().length;
    if (count > lastPendingCount && !scrolledUp()) {
      scrollerRef?.followEnd(intent);
    }
    lastPendingCount = count;
  });
  effect(() => {
    scopeKey();
    const atTurnBoundary = startsAtTurnBoundary(
      props.items,
      props.itemOffsets,
      props.transcriptBase,
      props.turnRecords,
      props.transcriptEpoch,
    );
    const shouldLoad = decideHistoryFill({
      catchingUp: !!props.catchingUp,
      connected: props.connected,
      moreHistory: props.moreHistory,
      loadingHistory: props.loadingHistory,
      historyLimited: props.historyLimited,
      turnsReady: props.turnsReady !== false,
      inFlight: inFlight(),
      autoStopped: autoStopped(),
      atTurnBoundary,
      underfilled: underfilled(),
    });
    if (shouldLoad) triggerEarlier(false);
  });
  const viewportLayout = signal(0);
  let lastViewportSize: LayoutSize | undefined;
  return (
    <NearImages.Provider
      value={{
        near: props.onNearMedia,
        connected: () => props.connected,
        mediaRevision: props.mediaRevision ?? (() => props.media),
        viewportLayout,
        scroller,
        viewport: () => viewport,
      }}
    >
      <View
        class="relative flex-1 min-h-0"
        ref={(ref) => {
          viewport = ref;
        }}
        onLayout={({ bounds: { size } }) => {
          const update = nextLayoutSize(lastViewportSize, size);
          lastViewportSize = update.next;
          if (update.changed) viewportLayout.set(viewportLayout() + 1);
        }}
      >
        {/* One selectable area across the virtualized transcript lets selection span
            paragraphs, code blocks, and adjacent turns while keeping the floating button out. */}
        <View selectable class="flex-1 min-h-0">
          <MessageScroller
            ref={(ref) => {
              scrollerRef = ref;
            }}
            instance={scroller}
            testID="transcript"
            initialPosition={
              props.savedScrollPosition && !props.savedScrollPosition.atEnd
                ? {
                    id: props.savedScrollPosition.id,
                    offset: props.savedScrollPosition.offset,
                  }
                : undefined
            }
            reportsPosition
            onReaderInput={({ intent: next, end: following }) => {
              if (next <= intent) return;
              intent = next;
              restoredStart = undefined;
              reachedTail = undefined;
              restoring = undefined;
              // Invalidate local restores without erasing the last confirmed
              // place in the session cache while a new measurement is pending.
              if (following) remember(end);
              else {
                reading = undefined;
                scrolledUp.set(true);
              }
            }}
            onPositionChange={({ state }) => {
              if (state.intent !== intent) return;
              scrollerState.set(state);
              underfilled.set(state.underfilled);
              if (!restoring && rows().length > 0) {
                const at = state.position;
                if (restoredStart) {
                  // The old offset may overshoot a shorter replacement list and
                  // re-enable follow while the saved first row is being placed.
                  if (state.following && state.distance < 0) return;
                  const id = restoredStart;
                  restoredStart = undefined;
                  if (state.following && state.distance > 0 && at?.id === id) {
                    scrollerRef?.restore({ id, offset: 0, intent });
                    return;
                  }
                }
                // On release the last row's estimate can disagree with the
                // list's actual scroll range. Only resume at an unchanged edge.
                const edge = state.scrollOffset + state.viewportHeight;
                const atLimit =
                  !state.following &&
                  state.scrollOffset > 0 &&
                  edge >= state.contentHeight &&
                  at?.id === lastRowId();
                if (atLimit && reachedTail === edge && state.distance > 0) {
                  scrollerRef?.followEnd(intent);
                }
                reachedTail = atLimit && state.distance === 0 ? edge : undefined;
                if (state.following) remember(end);
                else if (at && byId().has(at.id)) {
                  const item = state.item ?? undefined;
                  const owners = byId().get(at.id)?.projected?.partOwners;
                  remember({
                    atEnd: false,
                    id: at.id,
                    offset: at.offset,
                    itemId: item && (owners?.get(item.id) ?? item.id),
                    item,
                  });
                }
              }
              props.onFollowChange?.(state.following ?? false);
            }}
            keys={rowKeys()}
            autoScroll
            followOnDisjoint
            onLoadMoreAtStart={
              props.moreHistory &&
              props.connected &&
              !props.catchingUp &&
              props.turnsReady !== false &&
              !autoStopped() &&
              scrolledUp()
                ? () => triggerEarlier(true)
                : undefined
            }
            loadingEarlier={loadingEarlier()}
            header={
              <If
                when={
                  !props.connected || props.catchingUp || props.moreHistory || props.historyLimited
                }
              >
                <View class="px-4 py-2">
                  <If when={!props.connected}>
                    <Text testID="session-offline" size="xs" tone="muted">
                      {t("devices.offline")}
                    </Text>
                  </If>
                  <If when={props.connected && props.catchingUp}>
                    <CatchingUp />
                  </If>
                  <If when={props.moreHistory}>
                    <Button
                      testID="older-messages"
                      variant="ghost"
                      disabled={loadingEarlier() || !props.connected}
                      onPress={() => triggerEarlier(true)}
                    >
                      {loadingEarlier() ? t("session.loadingEarlier") : t("session.earlier")}
                    </Button>
                  </If>
                  <If when={props.historyLimited}>
                    <Text size="xs" tone="muted">
                      {t("session.historyLimit")}
                    </Text>
                  </If>
                </View>
              </If>
            }
            footer={
              <>
                <If when={request()}>
                  <View class="w-full max-w-196 self-center px-4 py-3">
                    <GuestAttribution guest={request()?.guest} />
                    <AgentRequest
                      title={request() ? requestSummary(request()!) : ""}
                      icon={
                        request()?.kind.case === "permission"
                          ? "Shield01"
                          : request()?.kind.case === "start"
                            ? "Play"
                            : "HelpCircle"
                      }
                      waiting={{
                        summary: request() ? requestSummary(request()!) : "",
                        meta: sharedText("request.waiting"),
                      }}
                    />
                  </View>
                </If>
                <If when={pending()}>
                  <View class="w-full max-w-196 self-center px-4 py-3">
                    <AgentTurn
                      id="pending"
                      status="running"
                      parts={[]}
                      startedAt={pendingSince()}
                    />
                  </View>
                </If>
                <If when={failure()}>
                  <View class="w-full max-w-196 self-center px-4 py-3">
                    <MessageError
                      title={sharedText(
                        failure()?.outcome.status === TurnStatus.INTERRUPTED
                          ? "turn.interrupted"
                          : "turn.failed",
                      )}
                      descriptionSlot={
                        <View>
                          <If when={failure()?.outcome.error}>
                            <Text>{failure()?.outcome.error}</Text>
                          </If>
                          <If when={failure()?.via && props.nameVia?.(failure()!.via!)}>
                            <Text>
                              {sharedText("turn.viaTooltip").replace(
                                "{where}",
                                props.nameVia?.(failure()!.via!)?.full ?? "",
                              )}
                            </Text>
                          </If>
                        </View>
                      }
                    />
                  </View>
                </If>
                <Each of={messages()} key={(entry) => entry.key}>
                  {(entry) => (
                    <View
                      testID={`pending-message:${entry().status}`}
                      class="w-full max-w-196 self-center px-4 py-3"
                    >
                      <UserMessage>
                        <TranscriptAttachments
                          attachments={entry().attachments}
                          media={props.media}
                          scope={sessionScope()}
                          onLoadMedia={props.onLoadMedia}
                          onDownloadFile={props.onDownloadFile}
                          canDownloadFile={props.canDownloadFile}
                          downloadState={props.downloadState}
                          downloadBusy={props.downloadBusy}
                          onClearDownloadError={props.onClearDownloadError}
                        />
                        <If when={entry().text.trim().length > 0}>
                          <UserMessageText>{entry().text}</UserMessageText>
                        </If>
                      </UserMessage>
                      <View class="mt-1 items-end gap-1">
                        <View class="flex-row flex-wrap items-center justify-end gap-2">
                          <Text
                            size="xs"
                            tone={entry().status === "sending" ? "muted" : "destructive"}
                          >
                            {entry().statusLabel}
                          </Text>
                          <If when={entry().onViewCard}>
                            <Button
                              size="sm"
                              variant="outline"
                              onPress={() => entry().onViewCard?.()}
                            >
                              View card
                            </Button>
                          </If>
                          <If when={entry().onRetry}>
                            <Button size="sm" variant="outline" onPress={() => entry().onRetry?.()}>
                              {sharedText("voice.retry")}
                            </Button>
                          </If>
                          <If when={entry().onCheck}>
                            <Button size="sm" variant="outline" onPress={() => entry().onCheck?.()}>
                              Check again
                            </Button>
                          </If>
                          <If when={entry().onPutBack}>
                            <Button size="sm" variant="ghost" onPress={() => entry().onPutBack?.()}>
                              {sharedText("queue.edit")}
                            </Button>
                          </If>
                          <If when={entry().onDismiss}>
                            <Button size="sm" variant="ghost" onPress={() => entry().onDismiss?.()}>
                              {entry().localCard ? "Remove" : "Dismiss notice"}
                            </Button>
                          </If>
                        </View>
                        <If when={entry().detail}>
                          <Text size="xs" tone="destructive">
                            {entry().detail}
                          </Text>
                        </If>
                        <If when={entry().note}>
                          <Text size="xs" tone="muted">
                            {entry().note}
                          </Text>
                        </If>
                      </View>
                    </View>
                  )}
                </Each>
              </>
            }
            label={t("session.conversation")}
            empty={
              <If
                when={
                  !props.running &&
                  !request() &&
                  !messages().length &&
                  props.connected &&
                  !props.catchingUp
                }
              >
                <View class="p-6">
                  <Text tone="muted">{t("session.empty")}</Text>
                </View>
              </If>
            }
            renderItem={({ key }) => {
              const initial = byId().get(key);
              if (!initial) return null;
              const row = () => byId().get(key) ?? initial;
              // Until the running turn shows something, the last one stays as it ended.
              const running = () => props.running && key === lastRowId() && !bounds()?.before;
              const envelope = () => receivedEnvelope(row().prompt);
              return (
                <If
                  when={row().prompt}
                  else={
                    <TurnView
                      scroller={scroller}
                      readingHistory={scrolledUp()}
                      row={row().projected!.row}
                      guest={
                        row().projected!.row.user
                          ? records().get(row().projected!.row.user!.id)?.guest
                          : undefined
                      }
                      selection={props.selection}
                      startedAt={
                        (running() ? runningSince() : undefined) ?? row().projected!.startedAt
                      }
                      timing={(() => {
                        const record = row()
                          .projected!.row.items.map((item) => records().get(item.id))
                          .find((item) => !!item?.startedMs);
                        return record?.startedMs
                          ? {
                              startedAt: Number(record.startedMs),
                              endedAt: record.endedMs ? Number(record.endedMs) : undefined,
                            }
                          : undefined;
                      })()}
                      index={row().projected!.index}
                      projectedPlans={row().projected!.projectedPlans}
                      liveIds={props.liveIds ?? []}
                      attachments={
                        props.attachments?.[key] ?? placement().matches.get(key)?.attachments ?? []
                      }
                      media={props.media}
                      imageScope={sessionScope()}
                      onLoadMedia={props.onLoadMedia}
                      onDownloadFile={props.onDownloadFile}
                      canDownloadFile={props.canDownloadFile}
                      onPreviewFile={props.onPreviewFile}
                      downloadState={props.downloadState}
                      downloadBusy={props.downloadBusy}
                      onClearDownloadError={props.onClearDownloadError}
                      modelName={props.modelName}
                      via={(() => {
                        const record = row()
                          .projected!.row.items.map((item) => records().get(item.id))
                          .find((item) => !!item?.via);
                        return record?.via ? props.nameVia?.(record.via) : undefined;
                      })()}
                      onFork={props.onFork}
                      forkableIds={props.forkableIds}
                      forkBusy={props.forkBusy}
                      onEdit={
                        props.editableIds?.includes(row().projected!.row.id)
                          ? props.onEdit
                          : undefined
                      }
                      onRetry={
                        props.retryableIds?.includes(row().projected!.row.id)
                          ? props.onRetry
                          : undefined
                      }
                      onDelete={
                        props.deletableIds?.includes(row().projected!.row.id)
                          ? props.onDelete
                          : undefined
                      }
                      canOpenMessageParty={props.canOpenMessageParty}
                      onOpenMessageParty={props.onOpenMessageParty}
                      onShowLocalPath={props.onShowLocalPath}
                      connected={props.connected}
                      cancelling={props.session?.state === SessionState.CANCELLING}
                      running={running()}
                      a2ui={a2uiContext}
                    />
                  }
                >
                  <View
                    class={`w-full max-w-196 self-center px-4 pb-3 ${rows()[0]?.id === key ? "pt-4" : "pt-3"}`}
                  >
                    <If
                      when={envelope()}
                      else={
                        <UserMessage>
                          <GuestAttribution guest={row().prompt?.guest} />
                          <TranscriptAttachments
                            attachments={row().prompt?.attachments ?? []}
                            media={props.media}
                            scope={sessionScope()}
                            onLoadMedia={props.onLoadMedia}
                            onDownloadFile={props.onDownloadFile}
                            canDownloadFile={props.canDownloadFile}
                            downloadState={props.downloadState}
                            downloadBusy={props.downloadBusy}
                            onClearDownloadError={props.onClearDownloadError}
                          />
                          <If when={row().prompt?.prompt.trim()}>
                            <UserMessageText>{row().prompt?.prompt ?? ""}</UserMessageText>
                          </If>
                          <If
                            when={
                              (props.onRetry && props.retryableIds?.includes(key)) ||
                              (props.onEdit && props.editableIds?.includes(key)) ||
                              (props.onDelete && props.deletableIds?.includes(key))
                            }
                          >
                            <UserMessageFooter>
                              <If when={props.onRetry && props.retryableIds?.includes(key)}>
                                <UserMessageAction
                                  label={t("message.retry")}
                                  icon="Refresh"
                                  onPress={() => props.onRetry?.(key)}
                                />
                              </If>
                              <If when={props.onEdit && props.editableIds?.includes(key)}>
                                <UserMessageAction
                                  label={t("message.edit")}
                                  icon="PencilEdit01"
                                  onPress={() => props.onEdit?.(key)}
                                />
                              </If>
                              <If when={props.onDelete && props.deletableIds?.includes(key)}>
                                <UserMessageAction
                                  label={t("message.delete")}
                                  icon="Cancel01"
                                  onPress={() => props.onDelete?.(key)}
                                />
                              </If>
                            </UserMessageFooter>
                          </If>
                        </UserMessage>
                      }
                    >
                      <ReceivedMessage
                        envelope={envelope()!}
                        canOpenParty={props.canOpenMessageParty}
                        onOpenParty={props.onOpenMessageParty}
                        atMs={Number(row().prompt?.startedMs) || undefined}
                      />
                    </If>
                  </View>
                </If>
              );
            }}
          />
        </View>
        <View
          class="absolute left-0 right-0 bottom-4 items-center"
          style={{ pointerEvents: "box-none" }}
        >
          <MessageScrollerButton
            testID="scroll-to-end"
            scroller={scroller}
            state={scrollerState()}
            direction="end"
            summary={summary()}
            labels={{
              scrollToEnd: sharedText("scroller.end"),
              scrollToStart: sharedText("scroller.start"),
            }}
          />
        </View>
      </View>
    </NearImages.Provider>
  );
}
