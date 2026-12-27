import {
  Archive02Icon,
  BubbleChatIcon,
  HelpCircleIcon,
  HourglassIcon,
  PlayIcon,
  Settings02Icon,
  StopCircleIcon,
  Task01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type AgentToolCall, AgentTurnResult, AgentTurnTarget } from "@/components/agent-turn";
import { StatusMark, type StatusTone } from "@/components/status-mark";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import type { AskNow } from "./backgroundTasks.ts";
import { Markdown } from "./Markdown.tsx";
import { MessagePartyMeta, MessagePartyTitle } from "./MessageParties.tsx";
import type { Entry } from "./model.ts";
import {
  type MessageResult,
  type MessageStatus,
  type NodeToolView,
  nodeToolView,
} from "./nodeTool.ts";
import { duration } from "./turns.ts";
import { WatchOutput } from "./WatchOutput.tsx";

const icons = {
  send: BubbleChatIcon,
  ask: HelpCircleIcon,
  start: PlayIcon,
  stop: StopCircleIcon,
  archive: Archive02Icon,
  sessions: Task01Icon,
  wait: HourglassIcon,
  update: Settings02Icon,
  watch: HourglassIcon,
  unwatch: StopCircleIcon,
  watches: Task01Icon,
};
const tone = (status: NodeToolView["status"]): StatusTone =>
  status === "replied"
    ? "success"
    : status === "failed" || status === "refused" || status === "unreachable"
      ? "destructive"
      : status === "queued"
        ? "warning"
        : "neutral";

function Title({ view, active }: { view: NodeToolView; active: boolean }) {
  return (
    <span className="inline-flex max-w-full min-w-0 items-center gap-1">
      <span className="shrink-0">{t(`messages.${view.tool}.${active ? "running" : "done"}`)}</span>
      {view.target && (
        <span className="min-w-0 truncate">
          <MessagePartyTitle party={view.target} />
          <AgentTurnTarget>
            <MessagePartyMeta party={view.target} lead />
          </AgentTurnTarget>
        </span>
      )}
    </span>
  );
}
function Result({ result }: { result: MessageResult }) {
  const masked = useMasking();
  return (
    <div className="grid min-w-0 gap-2">
      {result.target && (
        <div className="text-sm">
          <MessagePartyTitle party={result.target} />
        </div>
      )}
      <span className="text-xs text-muted-foreground">{t(`messages.status.${result.status}`)}</span>
      {result.reply && (
        <AgentTurnResult lines={false} label={t("messages.reply")}>
          <Markdown text={result.reply} streaming={false} />
        </AgentTurnResult>
      )}
      {result.reason && (
        <AgentTurnResult lines={false} label={t("messages.reason")}>
          <Markdown text={privateText(result.reason, masked)} streaming={false} />
        </AgentTurnResult>
      )}
    </div>
  );
}
function Details({ view }: { view: NodeToolView }) {
  const masked = useMasking();
  return (
    <div className="grid min-w-0 gap-3">
      {view.watchNames?.length ? (
        <div className="text-sm">{view.watchNames.join(" · ")}</div>
      ) : view.tool === "watches" ? (
        <div className="text-sm text-muted-foreground">{t("watch.none")}</div>
      ) : null}
      {view.watchOutput && <WatchOutput output={view.watchOutput} />}
      {view.text && (
        <AgentTurnResult lines={false} label={t("messages.sent")}>
          <Markdown text={view.text} streaming={false} />
        </AgentTurnResult>
      )}
      {view.reply && (
        <AgentTurnResult lines={false} label={t("messages.reply")}>
          <Markdown text={view.reply} streaming={false} />
        </AgentTurnResult>
      )}
      {view.reason && (
        <AgentTurnResult lines={false} label={t("messages.reason")}>
          <Markdown text={privateText(view.reason, masked)} streaming={false} />
        </AgentTurnResult>
      )}
      {view.tool === "wait" &&
        view.results.length > 1 &&
        view.results.map((r) => <Result key={r.message} result={r} />)}
      {view.tool === "sessions" &&
        (view.sessions.length ? (
          view.sessions.map((p) => (
            <div key={p.uri} className="flex min-w-0 flex-wrap items-center gap-1 text-sm">
              <MessagePartyTitle party={p} />
              <span className="text-muted-foreground">
                <MessagePartyMeta party={p} project />
              </span>
            </div>
          ))
        ) : (
          <span className="text-sm text-muted-foreground">{t("messages.noSessions")}</span>
        ))}
    </div>
  );
}

function CardText({ text }: { text: string }) {
  const masked = useMasking();
  return (
    <section className="min-w-0 space-y-2 rounded-lg border p-3">
      <strong className="text-xs text-muted-foreground">AI card</strong>
      <div className="whitespace-pre-wrap wrap-anywhere text-sm">{privateText(text, masked)}</div>
    </section>
  );
}

export function nodeToolStep(
  e: Entry & { kind: "tool" },
  status: AgentToolCall["status"],
  asks: ReadonlyMap<string, MessageStatus>,
  sending?: AskNow,
): AgentToolCall | undefined {
  if (e.nodeTool === "ui_show" || /(^|[_.])ui_show$/.test(e.tool)) {
    let text = "";
    if (e.result && !e.result.running && !e.result.error && !e.result.truncated) {
      try {
        const value = JSON.parse(e.result.output);
        if (value?.a2ui?.version === "1.0" && typeof value.text === "string") text = value.text;
      } catch {
        /* Incomplete results never become markup. */
      }
    }
    return {
      type: "tool",
      id: e.id,
      status,
      kind: "node-card",
      title: "AI card",
      media: e.result && !e.result.running ? <CardText text={text || "Card unavailable."} /> : null,
    };
  }
  if (e.inputTruncated || e.result?.truncated) return;
  const view = nodeToolView(e.nodeTool, e.input, e.result?.output, e.result?.error, asks);
  if (!view) return;
  // Before its call returns, an ask stands as the Node says the message it
  // sent does: a start, with the session it started.
  if (!e.result && sending) {
    view.status = sending.status;
    if (sending.target) view.target = { ...view.target, ...sending.target };
  }
  const active = !e.result && !e.ended && (status === "running" || status === "waiting");
  const label = view.status
    ? t(`messages.status.${view.status}`)
    : active
      ? t(`messages.${view.tool}.pending`)
      : undefined;
  const elapsed =
    view.status === "replied" && e.durationMs !== undefined ? duration(e.durationMs) : undefined;
  const count = view.tool === "sessions" ? view.sessions.length : view.results.length;
  const counted =
    view.tool === "sessions"
      ? t(count === 1 ? "messages.sessionOne" : "messages.sessionCount", { n: count })
      : t(count === 1 ? "messages.replyOne" : "messages.replyCount", { n: count });
  const outcomeLabel =
    label ?? (e.result && (view.tool === "sessions" || view.tool === "wait") ? counted : undefined);
  // A call that failed is marked by the turn; a mark of its own would be a
  // second.
  const outcome = !outcomeLabel ? undefined : status === "error" ? (
    <span>{outcomeLabel}</span>
  ) : (
    <>
      <StatusMark
        label={outcomeLabel}
        tone={tone(view.status)}
        busy={active || view.status === "working"}
      />
      <span>
        {outcomeLabel}
        {elapsed && ` · ${elapsed}`}
      </span>
    </>
  );
  return {
    type: "tool",
    id: e.id,
    status,
    kind: `node-${view.tool}`,
    icon: <HugeiconsIcon icon={icons[view.tool]} strokeWidth={2} />,
    title: <Title view={view} active={active} />,
    ...(outcome ? { outcome } : {}),
    ...(view.reply || view.reason
      ? { progress: privateText((view.reply || view.reason).replace(/\s+/g, " ")) }
      : {}),
    ...(view.text ||
    view.reply ||
    view.reason ||
    view.results.length > 1 ||
    view.watchNames?.length ||
    view.watchOutput ||
    view.tool === "watches" ||
    view.tool === "sessions"
      ? { details: <Details view={view} /> }
      : {}),
  };
}
