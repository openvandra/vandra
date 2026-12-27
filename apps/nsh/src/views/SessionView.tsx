import {
  type Attachment,
  type Item,
  type Request,
  type Session,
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
  Text,
  UserMessage,
  UserMessageText,
} from "agentui/native";
import { cleanup, computed, effect, signal, View, type ViewRef } from "nsh";
import { decideHistoryFill, startsAtTurnBoundary } from "../client/history-fill.ts";
import { measured } from "../client/profile.ts";
import type { ScrollPosition } from "../client/session-cache.ts";
import { CatchingUp } from "./CatchingUp.tsx";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { sharedText, t } from "./messages.ts";
import { type NearHandler, NearImages } from "./NearTranscriptImages.tsx";
import { currentRequest, requestSummary } from "./requestWaiting.ts";
import { needsPendingTurn, type ProjectedRow, projectRows } from "./rowProjection.ts";
import type { ShownFile } from "./shownFiles.ts";
import { TranscriptAttachments } from "./TranscriptMedia.tsx";
import { TurnView } from "./TurnView.tsx";
import type { TranscriptMediaState } from "./transcriptMedia.ts";
import { failedTurn } from "./turnFailure.ts";
import { promptPlacements } from "./turnPrompts.ts";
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
  key: string;
  text: string;
  attachments: readonly Attachment[];
  status: "sending" | "failed" | "uncertain";
  statusLabel: string;
  detail?: string;
  note?: string;
  onRetry?: () => void;
  onCheck?: () => void;
  onPutBack?: () => void;
  onDismiss?: () => void;
};

export function SessionView(props: {
  items: Item[];
  sender?: string;
  pendingMessages?: readonly PendingMessageRow[];
  session?: Session;
  sessionKey?: string;
  savedScrollPosition?: ScrollPosition;
  onScrollPositionChange?: (position: ScrollPosition) => void;
  earlierTimeoutMs?: number;
  transcriptBase?: bigint;
  catchingUp?: boolean;
  liveIds?: readonly string[];
  attachments?: Readonly<Record<string, readonly Attachment[]>>;
  media?: TranscriptMediaState;
  onNearMedia?: NearHandler;
  onLoadMedia?: (blob: string) => void;
  onDownloadFile?: (file: ShownFile) => void;
  modelName?: (id: string) => string;
  nameVia?: (via: TurnVia) => { short: string; full: string } | undefined;
  onFork?: (id: string) => void;
  forkableIds?: readonly string[];
  forkBusy?: (id: string) => boolean;
  onEdit?: (id: string) => void;
  canOpenMessageParty?: (uri: string) => boolean;
  onOpenMessageParty?: (uri: string) => void;
  onShowLocalPath?: (path: string) => void;
  editableIds?: readonly string[];
  turnRecords?: readonly Turn[];
  turnsReady?: boolean;
  itemOffsets?: ReadonlyMap<string, bigint>;
  transcriptEpoch?: Uint8Array;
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
}) {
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
  const messages = computed(() =>
    (props.pendingMessages ?? []).filter((entry) => !placement().visible.has(entry.key)),
  );
  const rows = computed(() => {
    const { prompts } = placement();
    const next: Row[] = [];
    let from = 0;
    const append = (end: number) => {
      next.push(
        ...measured("projection", () =>
          projectRows(props.items.slice(from, end), props.requests, previous),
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
  const lastRowId = computed(() => rows().at(-1)?.id);
  const records = computed(() =>
    props.turnRecords && props.itemOffsets && props.transcriptEpoch
      ? turnRecordsForItems(props.turnRecords, props.itemOffsets, props.transcriptEpoch)
      : new Map(),
  );
  const request = () => currentRequest(props.requests);
  const failure = () => failedTurn(props.session, props.turnRecords ?? [], props.transcriptEpoch);
  const pending = () =>
    needsPendingTurn(props.running, rows().at(-1)?.projected?.row, props.requests);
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
  let viewport: ViewRef | undefined;
  let scrollerRef: MessageScrollerRef | undefined;
  const summary = () => scrollerSummary(props.requests);
  const underfilled = signal(false);
  const inFlight = signal(false);
  const autoStopped = signal(false);
  const scrolledUp = signal(Boolean(props.savedScrollPosition && !props.savedScrollPosition.atEnd));
  let lastOffset = 0;
  let fillGen = 0;
  let restoreGen = 0;
  let restoring = false;
  let disposed = false;
  cleanup(() => {
    disposed = true;
    fillGen++;
    restoreGen++;
  });
  const epochKey = (epoch?: Uint8Array) =>
    epoch?.length ? Array.from(epoch, (b) => b.toString(16).padStart(2, "0")).join("") : "";
  const sessionScope = computed(() => props.sessionKey ?? props.session?.id ?? "");
  const scopeKey = computed(() => `${sessionScope()}\0${epochKey(props.transcriptEpoch)}`);
  const applyRestore = (saved: ScrollPosition | undefined, gen: number) => {
    if (disposed || gen !== restoreGen) return;
    const ref = scrollerRef;
    if (!ref) return;
    if (saved && !saved.atEnd && byId().has(saved.id)) {
      scrolledUp.set(true);
      ref.restore({ id: saved.id, offset: saved.offset });
    } else {
      scrolledUp.set(false);
      ref.scrollToEnd();
    }
  };
  let lastSession: string | undefined;
  let lastScope: string | undefined;
  effect(() => {
    const scope = scopeKey();
    const currentSession = sessionScope();
    if (lastScope === undefined) {
      lastScope = scope;
      lastSession = currentSession;
      return;
    }
    if (scope === lastScope) return;
    const switchedSession = currentSession !== lastSession;
    lastScope = scope;
    lastSession = currentSession;
    fillGen++;
    inFlight.set(false);
    autoStopped.set(false);
    underfilled.set(false);
    lastOffset = 0;
    if (switchedSession) {
      const saved = props.savedScrollPosition;
      const gen = ++restoreGen;
      restoring = true;
      scrolledUp.set(Boolean(saved && !saved.atEnd));
      queueMicrotask(() => {
        if (disposed || gen !== restoreGen) return;
        applyRestore(saved, gen);
        requestAnimationFrame(() => {
          if (disposed || gen !== restoreGen) return;
          applyRestore(saved, gen);
          requestAnimationFrame(() => {
            if (disposed || gen !== restoreGen) return;
            restoring = false;
          });
        });
      });
    } else {
      scrolledUp.set(false);
    }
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
    const followEnd = !manual && !scrolledUp();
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
        if (progressed && followEnd) {
          scrolledUp.set(false);
          scrollerRef?.scrollToEnd();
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
      scrollerRef?.scrollToEnd();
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
  return (
    <NearImages.Provider
      value={{
        near: props.onNearMedia,
        connected: () => props.connected,
        scroller,
        viewport: () => viewport,
      }}
    >
      <View
        class="relative flex-1 min-h-0"
        ref={(ref) => {
          viewport = ref;
        }}
      >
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
          onPositionChange={({ state }) => {
            underfilled.set(state.underfilled);
            if (!restoring && !inFlight() && !props.loadingHistory) {
              if (!state.atEnd || (state.scrollOffset <= 1 && lastOffset > 1)) {
                scrolledUp.set(true);
              } else if (state.atEnd && state.scrollOffset > 1) {
                scrolledUp.set(false);
              }
              if (rows().length > 0) {
                if (state.atEnd) {
                  props.onScrollPositionChange?.({ atEnd: true });
                } else if (state.position && byId().has(state.position.id)) {
                  props.onScrollPositionChange?.({
                    atEnd: false,
                    id: state.position.id,
                    offset: state.position.offset,
                  });
                }
              }
            }
            lastOffset = state.scrollOffset;
            props.onFollowChange?.(state.atEnd);
          }}
          keys={rows().map((entry) => entry.id)}
          autoScroll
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
                  <AgentTurn id="pending" status="running" parts={[]} startedAt={pendingSince()} />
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
                            Dismiss notice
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
            const running = () => props.running && key === lastRowId();
            return (
              <If
                when={row().prompt}
                else={
                  <TurnView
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
                    onLoadMedia={props.onLoadMedia}
                    onDownloadFile={props.onDownloadFile}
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
                    canOpenMessageParty={props.canOpenMessageParty}
                    onOpenMessageParty={props.onOpenMessageParty}
                    onShowLocalPath={props.onShowLocalPath}
                    connected={props.connected}
                    running={running()}
                  />
                }
              >
                <View
                  class={`w-full max-w-196 self-center px-4 pb-3 ${rows()[0]?.id === key ? "pt-4" : "pt-3"}`}
                >
                  <UserMessage>
                    <GuestAttribution guest={row().prompt?.guest} />
                    <TranscriptAttachments
                      attachments={row().prompt?.attachments ?? []}
                      media={props.media}
                      onLoadMedia={props.onLoadMedia}
                      onDownloadFile={props.onDownloadFile}
                    />
                    <If when={row().prompt?.prompt.trim()}>
                      <UserMessageText>{row().prompt?.prompt ?? ""}</UserMessageText>
                    </If>
                  </UserMessage>
                </View>
              </If>
            );
          }}
        />
        <View
          class="absolute left-0 right-0 bottom-4 items-center"
          style={{ pointerEvents: "box-none" }}
        >
          <MessageScrollerButton
            testID="scroll-to-end"
            scroller={scroller}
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
