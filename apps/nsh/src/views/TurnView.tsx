import { type Attachment, type Guest, type Item, ToolKind } from "@vandra/app";
import {
  AgentTurn,
  AgentTurnDetail,
  AgentTurnDetails,
  AgentTurnFact,
  AgentTurnFooter,
  AgentTurnInfo,
  type AgentTurnPart,
  Checkbox,
  CodeBlock,
  CodeBlockContent,
  CopyButton,
  DropdownMenu,
  DropdownMenuItem,
  Icon,
  IconButton,
  Marker,
  MarkerContent,
  MarkerIcon,
  Text,
  TodoList,
  UsageSummary,
  UserMessage,
  UserMessageAction,
  UserMessageFooter,
  UserMessageText,
} from "agentui/native";
import { computed, type JSX, signal, View } from "nsh";
import { A2uiTurnCard, type A2uiTurnContext } from "../a2ui/A2uiTurnCard.tsx";
import { isUiShowTool } from "../a2ui/transcript.ts";
import type { AttachmentDownloadState } from "../attachment-downloads.ts";
import { liveText } from "../client/live-text.ts";
import {
  indexedToolPart,
  type TranscriptIndex,
  type TurnRow,
  turnStatus,
} from "../client/turns.ts";
import { messageEnvelope } from "../shared/messageEnvelope.ts";
import { retryMessage } from "../shared/retryMessage.ts";
import { Compaction } from "./Compaction.tsx";
import { editChanges, editToolParts } from "./editChanges.ts";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { LiveBody } from "./LiveBody.tsx";
import { sharedText, t } from "./messages.ts";
import type { PlanStep } from "./plan.ts";
import { ReceivedMessage } from "./ReceivedMessage.tsx";
import { ShownFiles } from "./ShownFiles.tsx";
import { type ShownFile, shownFilesForCall } from "./shownFiles.ts";
import { ToolDetails } from "./ToolDetails.tsx";
import { TranscriptAttachments, TranscriptImages } from "./TranscriptMedia.tsx";
import type { TranscriptMediaState } from "./transcriptMedia.ts";
import { turnDuration } from "./turnTiming.ts";

// The headless runtime makes Date.prototype read-only.
let onFormat: (() => void) | undefined;
export function observeTurnEndedTimeFormat(observer: () => void) {
  onFormat = observer;
  return () => {
    if (onFormat === observer) onFormat = undefined;
  };
}

export function TurnView(props: {
  row: TurnRow;
  scroller?: number;
  guest?: Guest;
  startedAt?: number;
  timing?: { startedAt: number; endedAt?: number };
  index: TranscriptIndex;
  projectedPlans: ReadonlyMap<string, PlanStep[]>;
  liveIds: readonly string[];
  attachments: readonly Attachment[];
  media?: TranscriptMediaState;
  imageScope?: string;
  onLoadMedia?: (blob: string) => void;
  onDownloadFile?: (file: ShownFile) => void;
  canDownloadFile?: (file: ShownFile) => boolean;
  onPreviewFile?: (file: ShownFile) => void;
  downloadState?: (blob: string) => AttachmentDownloadState;
  downloadBusy?: () => boolean;
  onClearDownloadError?: (blob: string) => void;
  modelName?: (id: string) => string;
  via?: { short: string; full: string };
  onFork?: (id: string) => void;
  forkableIds?: readonly string[];
  forkBusy?: (id: string) => boolean;
  onEdit?: (id: string) => void;
  onRetry?: (id: string) => void;
  onDelete?: (id: string) => void;
  canOpenMessageParty?: (uri: string) => boolean;
  onOpenMessageParty?: (uri: string) => void;
  onShowLocalPath?: (path: string) => void;
  running: boolean;
  readingHistory?: boolean;
  connected: boolean;
  cancelling?: boolean;
  a2ui?: A2uiTurnContext;
  selection?: {
    mode: "from" | "range" | "pick";
    selected: readonly string[];
    full: boolean;
    onToggle: (id: string) => void;
  };
}) {
  type Part = AgentTurnPart & {
    content?: () => JSX.Element;
    details?: () => JSX.Element;
    media?: () => JSX.Element;
  };
  type Case = NonNullable<Item["kind"]["case"]>;
  type Value<C extends Case> = Extract<Item["kind"], { case: C }>["value"];
  const itemsById = computed(() => new Map(props.row.items.map((item) => [item.id, item])));
  // The turn draws a part's content once for its id, and never again: the
  // content follows the item as it changes instead of keeping the first.
  const latest = <C extends Case>(id: string, kind: C, first: Value<C>) =>
    computed(() => {
      const now = itemsById().get(id)?.kind;
      return now?.case === kind ? (now.value as Value<C>) : first;
    });
  const renderPart = (item: Item): Part[] => {
    const kind = item.kind;
    if (kind.case === "plan" && !props.projectedPlans.get(item.id)?.length) return [];
    if (kind.case === "plan")
      return [
        {
          type: "content",
          id: item.id,
          content() {
            return (
              <TodoList
                title={t("plan.title")}
                items={(props.projectedPlans.get(item.id) ?? []).map((step) => ({
                  id: step.key,
                  title: step.text,
                  status: step.status,
                }))}
              />
            );
          },
        },
      ];
    if (kind.case === "usage") {
      return [];
    }
    if (kind.case === "notice")
      return [
        {
          type: "content",
          id: item.id,
          content() {
            const notice = latest(item.id, "notice", kind.value);
            return <Text tone={notice().error ? "destructive" : "muted"}>{notice().text}</Text>;
          },
        },
      ];
    if (kind.case === "compaction")
      return [
        {
          type: "content",
          // A stop or error notice can replace this item under the same id.
          // Give the native content slot a distinct lifetime in that case.
          id: `compaction:${item.id}`,
          content() {
            const compaction = latest(item.id, "compaction", kind.value);
            // Only a live start dates the operation. Recorded timestamps may
            // denote completion, and the enclosing turn can be much older.
            const start = () => Number(itemsById().get(item.id)?.atMs ?? 0n);
            // A summary-free completion can reach this slot before the
            // transcript. It clears the start on the same id. Older agents
            // never send a start, so their live labels still animate.
            const live = () =>
              props.liveIds.includes(item.id) &&
              !compaction().summary &&
              (!item.atMs || start() > 0);
            return (
              <Compaction
                summary={compaction().summary}
                running={live()}
                paused={!props.connected || !props.running || !!props.cancelling}
                startedAt={live() && start() > 0 && start() !== startedAt() ? start() : undefined}
              />
            );
          },
        },
      ];
    if (kind.case === "toolCall") {
      const part = indexedToolPart(item, props.index);
      const result = props.index.results.get(kind.value.callId);
      const images = result?.images ?? [];
      // Read the raw result output rather than part.output, which indexedToolPart
      // clears while a liveText buffer is attached.
      const shown = shownFilesForCall(kind.value, result?.output ?? "");
      const now = () => {
        const call = latest(item.id, "toolCall", kind.value);
        const result = computed(() => props.index.results.get(call().callId));
        return { call, result };
      };
      const changes =
        kind.value.kind === ToolKind.EDIT ? editChanges(item.id, kind.value.changes) : [];
      const steps: Part[] =
        kind.value.kind === ToolKind.EDIT
          ? editToolParts(part, changes)
          : [
              {
                ...part,
                details() {
                  const { call, result } = now();
                  return (
                    <ToolDetails
                      input={call().input}
                      inputTruncated={call().inputTruncated}
                      source={result()}
                      output={liveText(result()) ? undefined : result()?.output}
                      outputTruncated={!!(result()?.outputTruncated || result()?.outputHeadCut)}
                      images={call().kind === ToolKind.READ ? (result()?.images ?? []) : []}
                      media={props.media}
                      imageScope={props.imageScope}
                      onLoadMedia={props.onLoadMedia}
                      onDownloadFile={props.onDownloadFile}
                      canDownloadFile={props.canDownloadFile}
                      downloadState={props.downloadState}
                      downloadBusy={props.downloadBusy}
                      onClearDownloadError={props.onClearDownloadError}
                    />
                  );
                },
              },
            ];
      const hasDirectImages = images.length > 0 && kind.value.kind !== ToolKind.READ;
      const hasShown = shown.media.length > 0 || shown.files.length > 0;
      const hasUiCard = Boolean(props.a2ui) && isUiShowTool(kind.value.tool, kind.value.nodeTool);
      if ((hasDirectImages || hasShown || hasUiCard) && steps[0]) {
        steps[0] = {
          ...steps[0],
          media() {
            const { call, result } = now();
            const files = computed(() => shownFilesForCall(call(), result()?.output ?? ""));
            const directImages = computed(() =>
              call().kind === ToolKind.READ ? [] : (result()?.images ?? []),
            );
            return (
              <View class="gap-2">
                <If when={hasUiCard && Boolean(props.a2ui)}>
                  <A2uiTurnCard messageId={props.row.id} itemId={item.id} context={props.a2ui!} />
                </If>
                <If when={directImages().length > 0}>
                  <TranscriptImages
                    images={directImages()}
                    media={props.media}
                    scope={props.imageScope}
                    onLoadMedia={props.onLoadMedia}
                    onDownloadFile={props.onDownloadFile}
                    canDownloadFile={props.canDownloadFile}
                    downloadState={props.downloadState}
                    downloadBusy={props.downloadBusy}
                    onClearDownloadError={props.onClearDownloadError}
                  />
                </If>
                <If when={files().media.length > 0 || files().files.length > 0}>
                  <ShownFiles
                    media={files().media}
                    files={files().files}
                    sources={props.media}
                    imageScope={props.imageScope}
                    onLoadMedia={props.onLoadMedia}
                    onDownload={props.onDownloadFile}
                    canDownload={props.canDownloadFile}
                    onPreview={props.onPreviewFile}
                    downloadState={props.downloadState}
                    downloadBusy={props.downloadBusy}
                    onClearDownloadError={props.onClearDownloadError}
                  />
                </If>
              </View>
            );
          },
        };
      }
      return steps;
    }
    if (kind.case === "toolResult") {
      if (props.index.calls.has(kind.value.callId)) return [];
      return [
        {
          type: "content",
          id: item.id,
          content() {
            const result = latest(item.id, "toolResult", kind.value);
            return (
              <View class="gap-2">
                <Text tone="muted">{t("tool.earlierCall")}</Text>
                <If
                  when={liveText(result())}
                  else={
                    <CodeBlock>
                      <CodeBlockContent continuous text={result().output} />
                    </CodeBlock>
                  }
                >
                  <LiveBody source={result()} fallback="" />
                </If>
                <TranscriptImages
                  images={result().images}
                  media={props.media}
                  scope={props.imageScope}
                  onLoadMedia={props.onLoadMedia}
                  onDownloadFile={props.onDownloadFile}
                  canDownloadFile={props.canDownloadFile}
                  downloadState={props.downloadState}
                  downloadBusy={props.downloadBusy}
                  onClearDownloadError={props.onClearDownloadError}
                />
              </View>
            );
          },
        },
      ];
    }
    if (kind.case === "reasoning")
      return [
        {
          type: "reasoning",
          id: item.id,
          details() {
            const value = latest(item.id, "reasoning", kind.value);
            return <LiveBody source={value()} fallback={liveText(value()) ? "" : value().text} />;
          },
          status: props.liveIds.includes(item.id) ? "running" : "done",
        },
      ];
    if (kind.case === "agent")
      return [
        {
          type: "content",
          id: item.id,
          content() {
            const agent = latest(item.id, "agent", kind.value);
            const answer = () => (
              <LiveBody
                source={agent()}
                fallback={liveText(agent()) ? "" : agent().text}
                answer
                live={props.liveIds.includes(item.id)}
                onShowLocalPath={props.onShowLocalPath}
              />
            );
            const selected = () => !!props.selection?.selected.includes(item.id);
            return (
              <If when={props.selection && props.selection.mode !== "from"} else={answer()}>
                <View class="flex-row items-start gap-3">
                  {/* Beside a message longer than the page, wherever it is read. */}
                  <View class="sticky top-2">
                    <Checkbox
                      testID={`share-select:${item.id}`}
                      accessibilityLabel={sharedText("share.select")}
                      checked={selected()}
                      disabled={!!props.selection?.full && !selected()}
                      onCheckedChange={() => props.selection?.onToggle(item.id)}
                    />
                  </View>
                  <View class="flex-1 min-w-0">{answer()}</View>
                </View>
              </If>
            );
          },
        },
      ];
    return [];
  };
  const cache = new Map<string, { dependencies: unknown[]; parts: Part[] }>();
  const endedAt = computed(() =>
    props.timing
      ? props.timing.endedAt
      : Number(props.row.items.findLast((item) => item.atMs > 0n)?.atMs ?? 0n) || undefined,
  );
  const startedAt = computed(() => props.timing?.startedAt ?? props.startedAt);
  const duration = computed(() => {
    if (props.running) return undefined;
    const start = startedAt();
    const end = endedAt();
    return start && end && end >= start ? turnDuration(end - start) : undefined;
  });
  const endedTime = computed(() => {
    const end = endedAt();
    if (!end) return undefined;
    onFormat?.();
    return new Date(end).toLocaleTimeString("en", {
      hour: "numeric",
      minute: "2-digit",
    });
  });
  const forkBusy = () => !!props.forkBusy?.(forkItem()?.id ?? "");
  const forkItem = () =>
    props.row.items.findLast(
      (item) => item.kind.case === "agent" && props.forkableIds?.includes(item.id),
    );
  const answer = computed(() =>
    props.running
      ? ""
      : props.row.items
          .flatMap((item) => (item.kind.case === "agent" ? [item.kind.value.text] : []))
          .join("\n\n"),
  );
  const usage = computed(() => {
    const kind = props.row.items.findLast((item) => item.kind.case === "usage")?.kind;
    return kind?.case === "usage" ? kind.value : undefined;
  });
  const model = computed(() => {
    const id = usage()?.model;
    return id ? (props.modelName?.(id) ?? id) : undefined;
  });
  const hasVia = computed(() => Boolean(props.via));
  const viaShort = computed(() => props.via?.short);
  const viaFull = computed(() => props.via?.full);
  const parts = computed(() => {
    const retained = new Set<string>();
    const result = props.row.items.flatMap((item) => {
      retained.add(item.id);
      const kind = item.kind;
      const callId =
        kind.case === "toolCall" || kind.case === "toolResult" ? kind.value.callId : undefined;
      const dependencies = [
        item,
        props.liveIds.includes(item.id),
        props.imageScope,
        props.onLoadMedia,
        props.onDownloadFile,
        props.canDownloadFile,
        props.onPreviewFile,
        props.downloadState,
        props.downloadBusy,
        props.onClearDownloadError,
        props.onShowLocalPath,
        callId === undefined ? undefined : props.index.results.get(callId),
        callId === undefined ? false : props.index.calls.has(callId),
        callId === undefined ? false : props.index.waiting.has(callId),
        kind.case === "plan" ? props.projectedPlans.get(item.id) : undefined,
        kind.case === "agent" ? props.selection?.mode : undefined,
      ];
      const previous = cache.get(item.id);
      if (previous && dependencies.every((value, i) => value === previous.dependencies[i]))
        return previous.parts;
      const value = renderPart(item);
      cache.set(item.id, { dependencies, parts: value });
      return value;
    });
    for (const id of cache.keys()) if (!retained.has(id)) cache.delete(id);
    const renderers = new Map<string, () => JSX.Element>();
    const data = result.map(({ content, details, media, ...part }) => {
      const slots: string[] = [];
      if (content) {
        renderers.set(`content:${part.id}`, content);
        slots.push("content");
      }
      if (details) {
        renderers.set(`details:${part.id}`, details);
        slots.push("details");
      }
      if (media) {
        renderers.set(`media:${part.id}`, media);
        slots.push("media");
      }
      return { ...part, slots };
    });
    return { data, renderers };
  });
  const userText = () =>
    props.row.user?.kind.case === "user" ? props.row.user.kind.value.text : "";
  const caption = computed(() => {
    const text = userText();
    if (!props.attachments.length) return text;
    // The agent may echo the paths the Node appended to this prompt.
    const lines = text.split("\n");
    while (lines.length) {
      const path = /^\[Attached: (.+)\]$/.exec(lines.at(-1) ?? "")?.[1];
      if (!path || !props.attachments.some((file) => file.name === path.split("/").at(-1))) break;
      lines.pop();
    }
    return lines.join("\n");
  });
  const retry = () => retryMessage(userText());
  const envelope = () =>
    props.row.user?.kind.case === "user" &&
    !props.row.user.kind.value.images.length &&
    !props.attachments.length
      ? messageEnvelope(userText())
      : undefined;
  const unfolded = signal(false);
  const userMessage = () => (
    <If
      when={retry()}
      else={
        <If
          when={envelope()}
          else={
            <UserMessage>
              <GuestAttribution guest={props.guest} />
              <TranscriptAttachments
                attachments={props.attachments}
                images={
                  props.row.user?.kind.case === "user" ? props.row.user.kind.value.images : []
                }
                media={props.media}
                scope={props.imageScope}
                onLoadMedia={props.onLoadMedia}
                onDownloadFile={props.onDownloadFile}
                canDownloadFile={props.canDownloadFile}
                downloadState={props.downloadState}
                downloadBusy={props.downloadBusy}
                onClearDownloadError={props.onClearDownloadError}
              />
              <If when={caption().trim()}>
                <UserMessageText onOpenChange={({ open }) => unfolded.set(open)}>
                  {caption()}
                </UserMessageText>
              </If>
              <If when={props.onRetry || props.onEdit || props.onDelete}>
                <UserMessageFooter>
                  <If when={props.onRetry}>
                    <UserMessageAction
                      label={t("message.retry")}
                      icon="Refresh"
                      onPress={() => props.onRetry?.(props.row.id)}
                    />
                  </If>
                  <If when={props.onEdit}>
                    <UserMessageAction
                      label={t("message.edit")}
                      icon="PencilEdit01"
                      onPress={() => props.onEdit?.(props.row.id)}
                    />
                  </If>
                  <If when={props.onDelete}>
                    <UserMessageAction
                      label={t("message.delete")}
                      icon="Cancel01"
                      onPress={() => props.onDelete?.(props.row.id)}
                    />
                  </If>
                </UserMessageFooter>
              </If>
            </UserMessage>
          }
        >
          <View class="gap-2">
            <GuestAttribution guest={props.guest} />
            <ReceivedMessage
              canOpenParty={props.canOpenMessageParty}
              onOpenParty={props.onOpenMessageParty}
              envelope={envelope()!}
              atMs={Number(props.row.user?.atMs ?? 0n) || undefined}
            />
          </View>
        </If>
      }
    >
      <Marker accessibilityLiveRegion="polite">
        <MarkerIcon>
          <Icon name="Repeat" />
        </MarkerIcon>
        <MarkerContent>
          {sharedText("retry.label")
            .replace("{n}", String(retry()?.attempt ?? 0))
            .replace("{of}", String(retry()?.of ?? 0))}
        </MarkerContent>
      </Marker>
    </If>
  );
  return (
    <View class="w-full max-w-196 self-center px-4 py-3">
      <If
        when={props.row.user?.kind.case === "user"}
        else={
          <View>
            <AgentTurn
              id={props.row.id}
              scroller={props.scroller}
              status={turnStatus(props.row, props.running)}
              readingHistory={!!props.readingHistory}
              parts={parts().data}
              renderSlot={({ field, part }) =>
                parts().renderers.get(`${field}:${part}`)?.() ?? null
              }
              startedAt={props.running ? startedAt() : undefined}
              duration={duration()}
              connection={props.connected ? undefined : { offline: true }}
            />
            {/* Reserve exactly the native footer height while following a reply. */}
            <If
              when={!props.running && !!answer()}
              else={
                <If
                  when={props.running && props.row.items.some((item) => item.kind.case === "agent")}
                >
                  <AgentTurnFooter />
                </If>
              }
            >
              <AgentTurnFooter
                actions={
                  <View class="flex-row items-center gap-1">
                    <CopyButton value={answer()} />
                    <If when={props.onFork && forkItem()}>
                      <DropdownMenu
                        trigger={
                          <IconButton
                            icon="MoreHorizontal"
                            label={forkBusy() ? "Creating fork…" : "More reply actions"}
                            loading={forkBusy()}
                            disabled={forkBusy()}
                          />
                        }
                      >
                        <DropdownMenuItem
                          onPress={() => {
                            const item = forkItem();
                            if (item) props.onFork?.(item.id);
                          }}
                        >
                          Fork from here
                        </DropdownMenuItem>
                      </DropdownMenu>
                    </If>
                  </View>
                }
                info={
                  <AgentTurnInfo
                    details={
                      usage() || hasVia() ? (
                        <View>
                          <If when={hasVia()}>
                            <AgentTurnDetails>
                              <AgentTurnDetail label={sharedText("turn.via")}>
                                {viaFull()}
                              </AgentTurnDetail>
                            </AgentTurnDetails>
                          </If>
                          <If when={usage()}>
                            <UsageSummary
                              totals={[
                                {
                                  value: `${usage()!.input + usage()!.cacheRead + usage()!.cacheWrite + usage()!.output} tokens`,
                                  unit: "tokens",
                                },
                                ...(usage()!.priced
                                  ? [{ value: `$${usage()!.cost.toFixed(4)}`, unit: "USD" }]
                                  : []),
                              ]}
                            />
                          </If>
                        </View>
                      ) : undefined
                    }
                  >
                    {[
                      ...(hasVia()
                        ? [
                            <AgentTurnFact
                              tooltip={sharedText("turn.viaTooltip").replace(
                                "{where}",
                                viaFull() ?? "",
                              )}
                            >
                              {viaShort() ?? ""}
                            </AgentTurnFact>,
                          ]
                        : []),
                      ...(model() ? [model()!] : []),
                      ...(duration() ? [duration()!] : []),
                      ...(endedTime() ? [endedTime()!] : []),
                    ]}
                  </AgentTurnInfo>
                }
              />
            </If>
          </View>
        }
      >
        <If when={props.selection} else={userMessage()}>
          <View class="flex-row items-start gap-3">
            {/* Unfolded, its text has a bar across the top of the page: below that. */}
            <View class={unfolded() ? "sticky top-12" : "sticky top-2"}>
              <Checkbox
                testID={`share-select:${props.row.id}`}
                accessibilityLabel={sharedText("share.select")}
                checked={props.selection?.selected.includes(props.row.id)}
                disabled={props.selection?.full && !props.selection.selected.includes(props.row.id)}
                onCheckedChange={() => props.selection?.onToggle(props.row.id)}
              />
            </View>
            <View class="flex-1 min-w-0">{userMessage()}</View>
          </View>
        </If>
      </If>
    </View>
  );
}
