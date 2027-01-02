import { GitForkIcon, Robot01Icon, TaskDone01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { FileChangeKind, ToolKind } from "@vandra/app";
import { memo, type ReactNode, useContext } from "react";
import {
  type AgentToolCall,
  AgentTurn,
  type AgentTurnPart,
  AgentTurnResult,
} from "@/components/agent-turn";
import {
  AgentTurnDetail,
  AgentTurnDetails,
  AgentTurnFact,
  AgentTurnFooter,
  AgentTurnInfo,
  AgentTurnMore,
} from "@/components/agent-turn-footer";
import type { BrowserPage } from "@/components/browser";
import { ChipList, chipVariants } from "@/components/chip";
import type { CopyButtonLabels } from "@/components/copy-button";
import { MessageError } from "@/components/message-error";
import { ToolCallData, type ToolCallDataLabels } from "@/components/tool-call-data";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Attachment, AttachmentContent, AttachmentTitle } from "@/components/ui/attachment";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { Message, MessageContent } from "@/components/ui/message";
import type { LinkLoss } from "../node/retries.ts";
import { dateTimeFormat, formatNumber } from "../shared/format.ts";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PrivateCopy as CopyButton } from "../shared/PrivateCopy.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { callState, type Tasks, TasksContext } from "./backgroundTasks.ts";
import { useOpenCommand } from "./CommandPages.tsx";
import { unifiedDiff } from "./diff.ts";
import { SiteIcon } from "./favicons.tsx";
import { ToolImages } from "./images.tsx";
import { Markdown } from "./Markdown.tsx";
import { messageEnvelope } from "./messageEnvelope.ts";
import type { Entry, TaskNews } from "./model.ts";
import { modelLabel } from "./modelLabel.ts";
import { NameVia } from "./NameVia.ts";
import { NodeNote } from "./NodeNote.tsx";
import { nodeToolStep } from "./NodeToolStep.tsx";
import { OpenBeside } from "./OpenBeside.tsx";
import { Plan } from "./Plan.tsx";
import { useShow } from "./preview.tsx";
import { ReceivedMessage } from "./ReceivedMessage.tsx";
import { SelectionMessage } from "./ShareSelection.tsx";
import { ShownFiles } from "./ShownFiles.tsx";
import { SubagentSteps } from "./Subagent.tsx";
import { type Source, sources } from "./sources.ts";
import { timedSteers } from "./steerTimes.ts";
import { SentTranslation, TranslatedReply } from "./Translation.tsx";
import { TurnFailure } from "./TurnFailure.tsx";
import { TurnRoute } from "./TurnRoute.tsx";
import { toolMedia } from "./toolMedia.ts";
import { steerOccurrences } from "./translation.ts";
import { turnLabels } from "./turnLabels.ts";
import { callName, clock, duration, forkPoint, type Row, type TurnUsage, tokens } from "./turns.ts";
import type { ViaName } from "./turnVia.ts";
import { keyedFiles, SentActions, ShareMessageMenu } from "./UserMessage.tsx";
import { whyText } from "./unpriced.ts";
import { money } from "./usage.ts";
import { outputPage } from "./viewers.tsx";

type Tool = Entry & { kind: "tool" };

const fullDate = dateTimeFormat({ dateStyle: "full", timeStyle: "medium" });

// Calls of kinds the turn does not word itself, counted for a run's line.
const kinds = {
  web: (n: number) => (n === 1 ? t("tool.webOnce") : t("tool.webCount", { n })),
  agent: (n: number) => (n === 1 ? t("tool.agentOne") : t("tool.agentCount", { n })),
};

const own: Partial<Record<ToolKind, { kind: keyof typeof kinds; verb: "fetch" | "delegate" }>> = {
  [ToolKind.FETCH]: { kind: "web", verb: "fetch" },
  [ToolKind.DELEGATE]: { kind: "agent", verb: "delegate" },
};

// callStatus is a call's state. One left without a result in a turn that
// went on did not finish: it is done; in a turn that stopped or failed,
// the turn tells it stopped.
function callStatus(e: Tool, running: boolean, ended: boolean, waiting: boolean) {
  if (e.result && !e.result.running) return e.result.error ? "error" : "done";
  if (running && !e.ended) return waiting ? "waiting" : "running";
  return ended ? "running" : "done";
}

// ownTitle words a call of a kind the turn does not know.
function ownTitle(e: Tool, status: AgentToolCall["status"]): string {
  const kind = own[e.toolKind];
  if (!kind) {
    const call = callName(e.tool, e.title);
    return status === "error" ? t("tool.failed", { call }) : call;
  }
  const phase = status === "waiting" ? "running" : status;
  return t(`tool.${kind.verb}.${phase}`, { title: e.title || e.tool });
}

// ownDetails is what a call of an unknown kind shows opened: its input and
// what came of it.
function ownDetails(e: Tool): ReactNode {
  const out = e.result?.output ?? "";
  const note = e.result?.truncated ? t("tool.truncated") : undefined;
  const blocks: ReactNode[] = [];
  if (e.input || e.inputTruncated) {
    blocks.push(
      <ToolCallData
        key="input"
        title={t("tool.input")}
        value={e.inputTruncated ? t("request.truncated") : e.input}
        labels={dataLabels()}
      />,
    );
  }
  if (out || note) {
    blocks.push(
      <ToolOutput
        key="output"
        output={out}
        note={note}
        page={outputPage(e.callId, e.title || e.tool, out)}
      />,
    );
  }
  return blocks.length ? <div className="grid gap-2">{blocks}</div> : undefined;
}

const dataLabels = (): Partial<ToolCallDataLabels> => ({
  raw: t("tool.raw"),
  copy: t("code.copy"),
  copied: t("turn.copied"),
  failed: t("copy.failed"),
  empty: t("tool.empty"),
});

// ToolOutput is what a call gave back, which opens beside the conversation.
function ToolOutput({
  output,
  note,
  page,
}: {
  output: string;
  note: string | undefined;
  page: BrowserPage;
}) {
  const show = useShow();
  return (
    <ToolCallData
      title={t("tool.output")}
      value={output}
      language="ansi"
      note={note}
      actions={show && <OpenBeside onClick={() => show(page)} />}
      labels={dataLabels()}
    />
  );
}

const noTasks: Tasks = { running: new Set(), news: new Map(), asks: new Map(), sending: new Map() };

// taskStep is news of a background task, a step where the agent heard it:
// what ended, or what a watch saw, and what came of it opened.
function taskStep(e: Entry & { kind: "task" }): AgentToolCall {
  const said = e.result || e.event;
  return {
    type: "tool",
    id: e.id,
    kind: e.result || e.tokens > 0 ? "agent" : "task",
    icon: (
      <HugeiconsIcon
        icon={e.result || e.tokens > 0 ? Robot01Icon : TaskDone01Icon}
        strokeWidth={2}
      />
    ),
    status: e.status === "failed" ? "error" : "done",
    title: e.summary,
    ...(e.status !== "running" ? { outcome: taskFacts(e) } : {}),
    ...(said
      ? {
          details: (
            <AgentTurnResult lines={false}>
              <Markdown text={said} streaming={false} />
            </AgentTurnResult>
          ),
        }
      : {}),
  };
}

// taskFacts are what a task took, where its news says: "40s · 9 tools".
function taskFacts(news: TaskNews): string | undefined {
  const facts = [
    news.durationMs > 0 ? duration(news.durationMs) : "",
    news.toolUses > 0
      ? t(news.toolUses === 1 ? "task.tool" : "task.tools", { n: news.toolUses })
      : "",
    news.tokens > 0 ? t("task.tokens", { n: tokens(news.tokens) }) : "",
  ].filter(Boolean);
  return facts.length > 0 ? facts.join(" · ") : undefined;
}

// outputTruncation marks the missing end because the Node keeps the head.
function outputTruncation(truncated: boolean): AgentToolCall["outputTruncated"] {
  return truncated ? "end" : undefined;
}

// calls are a tool call's steps: one, or one for each file an edit changed.
function calls(
  e: Tool,
  callStatus: AgentToolCall["status"],
  running: boolean,
  tasks: Tasks,
): AgentToolCall[] {
  const node = nodeToolStep(e, callStatus, tasks.asks, tasks.sending.get(e.callId));
  if (node) return [node];
  // A call that left a task running in the background stands as the task
  // does, whatever its call returned.
  const news = tasks.news.get(e.callId);
  const status = callState(tasks, e.callId, callStatus);
  // The Node says which calls left a task running, by the task each names.
  const behind = !!e.result?.task || news !== undefined;
  const call = {
    type: "tool" as const,
    id: e.id,
    status,
    ...(news && status !== "running" ? { outcome: taskFacts(news) } : {}),
  };
  switch (e.toolKind) {
    case ToolKind.READ:
      return [{ ...call, kind: "read", path: e.title }];
    case ToolKind.SEARCH:
      return [{ ...call, kind: "search", pattern: e.title }];
    case ToolKind.EXECUTE:
      return [
        {
          ...call,
          kind: "command",
          command: e.title,
          ...(e.result
            ? { output: e.result.output, outputTruncated: outputTruncation(e.result.truncated) }
            : {}),
        },
      ];
    case ToolKind.EDIT:
      if (e.changes.length === 0) return [{ ...call, kind: "edit", path: e.title }];
      return e.changes.map((c, i) => ({
        ...call,
        id: i === 0 ? e.id : `${e.id}:${i}`,
        kind: c.kind === FileChangeKind.ADD ? "write" : "edit",
        path: c.movePath || c.path,
        ...(c.diff !== "" ? { diff: unifiedDiff(c) } : {}),
      }));
    case ToolKind.DELEGATE:
      return [
        {
          ...call,
          kind: "agent",
          icon: <HugeiconsIcon icon={Robot01Icon} strokeWidth={2} />,
          title: ownTitle(e, status),
          details: (
            <SubagentSteps
              call={e.callId}
              // Claude Code's subagents run on after their call returns:
              // until the turn they serve ends, or one in the background
              // until news of its end.
              running={behind ? status === "running" : running}
              steps={(entries, r) => parts(entries, r, false, noAsks, tasks)}
            />
          ),
        },
      ];
  }
  const d = ownDetails(e);
  const kind = own[e.toolKind]?.kind;
  return [
    {
      ...call,
      ...(kind ? { kind } : {}),
      title: ownTitle(e, status),
      ...(d ? { details: d } : {}),
    },
  ];
}

export function parts(
  entries: Entry[],
  running: boolean,
  ended: boolean,
  asking: ReadonlySet<string>,
  tasks: Tasks = noTasks,
  turn?: string,
): AgentTurnPart[] {
  let occurrences: ReturnType<typeof steerOccurrences> | undefined;
  // The plan shows once, as it stands at the last change in the turn.
  const lastPlan = entries.findLast((e) => e.kind === "plan")?.id;
  const out: AgentTurnPart[] = [];
  for (const e of entries) {
    switch (e.kind) {
      case "message": {
        const envelope =
          e.role === "user" && !e.images?.length && !e.files?.length
            ? messageEnvelope(e.text)
            : undefined;
        const steer = e.steer && !envelope;
        if (steer) occurrences ??= steerOccurrences(entries);
        const content = (
          <SelectionMessage id={e.id} user={e.role === "user"}>
            {envelope ? (
              <ReceivedMessage
                envelope={envelope}
                {...(e.timeMs !== undefined ? { timeMs: e.timeMs } : {})}
              />
            ) : e.steer ? (
              <>
                {e.images && <ToolImages images={e.images} />}
                {(e.files ? keyedFiles(e.files) : []).map(({ name, key }) => (
                  <Attachment key={key} size="sm">
                    <AttachmentContent>
                      <AttachmentTitle>{name}</AttachmentTitle>
                    </AttachmentContent>
                  </Attachment>
                ))}
                {e.text.trim() !== "" && (
                  <span className="wrap-anywhere whitespace-pre-wrap">
                    <SentTranslation source={e.text} turn={turn} steer={occurrences?.get(e.id)} />
                  </span>
                )}
                {e.viaToken !== undefined && (
                  <span className="block text-muted-foreground text-xs">
                    {t("message.viaToken", { name: e.viaToken })}
                  </span>
                )}
              </>
            ) : (
              <TranslatedReply item={e.id} text={e.text} live={e.live} />
            )}
            {e.role === "user" && !steer && <ShareMessageMenu id={e.id} live={e.live} />}
          </SelectionMessage>
        );
        out.push(
          steer
            ? {
                type: "steer",
                id: e.id,
                content,
                // Its actions under it, as a sent message's.
                footer: <SentActions id={e.id} text={e.text} live={e.live} />,
              }
            : { type: "content", id: e.id, content },
        );
        break;
      }
      case "reasoning":
        out.push({
          type: "reasoning",
          id: e.id,
          text: e.text,
          status: e.live && running ? "running" : "done",
        });
        break;
      case "plan":
        if (e.id === lastPlan && e.steps.length > 0)
          out.push({ type: "content", id: e.id, content: <Plan steps={e.steps} /> });
        break;
      case "notice":
        out.push({
          type: "content",
          id: e.id,
          content: e.error ? (
            <NoticeError text={e.text} />
          ) : (
            <Alert className="min-w-0">
              <AlertDescription className="min-w-0 wrap-anywhere whitespace-pre-wrap">
                {e.text}
              </AlertDescription>
            </Alert>
          ),
        });
        break;
      case "task":
        // News that only ends a task, beside news that said so, is not
        // a step of its own.
        if (e.summary) out.push(taskStep(e));
        break;
      case "tool": {
        const status = callStatus(e, running, ended, asking.has(e.callId));
        const steps = calls(e, status, running, tasks);
        const { shown, folded, files } = toolMedia(e);
        if (shown.length || files.length) {
          steps[0] = {
            ...steps[0]!,
            media: (
              <>
                {shown.length > 0 && <ToolImages images={shown} tool={e.title || e.tool} />}
                {files.length > 0 && <ShownFiles files={files} />}
              </>
            ),
          };
        }
        if (folded.length) {
          steps[0] = {
            ...steps[0]!,
            details: (
              <>
                {steps[0]!.details}
                <ToolImages images={folded} tool={e.title || e.tool} />
              </>
            ),
          };
        }
        out.push(...steps);
        break;
      }
    }
  }
  return out;
}

// pageOf is a call to open beside the conversation: a command's output,
// an edit's diff.
function pageOf(call: AgentToolCall): BrowserPage | undefined {
  if (call.diff) {
    return {
      id: `diff:${call.id}`,
      title: call.path ?? t("tool.output"),
      content: { type: "diff", diff: call.diff },
    };
  }
  if (call.command !== undefined) return outputPage(call.id, call.command, call.output ?? "");
  return undefined;
}

// backgroundCommand is the task of the command the entry of id left
// running in the background, if it is one.
function backgroundCommand(entries: Entry[], id: string): string | undefined {
  const e = entries.find((e) => e.id === id);
  return e?.kind === "tool" && e.toolKind === ToolKind.EXECUTE
    ? e.result?.task || undefined
    : undefined;
}

// answerText is what copying a turn copies: what the agent said after its
// last tool call.
function answerText(entries: Entry[]): string {
  const lastTool = entries.findLastIndex((e) => e.kind === "tool");
  return entries
    .slice(lastTool + 1)
    .flatMap((e) => (e.kind === "message" && e.role === "agent" ? [e.text] : []))
    .join("\n\n");
}

// endedAt is when the agent recorded the turn's last entry, if it says.
function endedAt(entries: Entry[]): number | undefined {
  const last = Math.max(...entries.map((e) => e.timeMs ?? -Infinity));
  return Number.isFinite(last) ? last : undefined;
}

// noAsks is a turn's calls no request asks about.
export const noAsks: ReadonlySet<string> = new Set();

// TurnView is an agent's turn. asking are the calls the agent waits for
// the reader on, as the Node's requests name them.
export const TurnView = memo(function TurnView({
  row,
  asking,
  last,
  since,
  connection,
  onFork,
}: {
  row: Row & { kind: "turn" };
  asking: ReadonlySet<string>;
  // last is the conversation's latest turn, whose footer always shows.
  last: boolean;
  // since is when the turn started, while it runs, if known.
  since?: number | undefined;
  // connection is how the link to the Node stands while it is lost.
  connection?: LinkLoss | undefined;
  // onFork copies the conversation through the item at, the turn's last.
  onFork?: (at: string) => void;
}) {
  useMessages();
  const show = useShow();
  const openCommand = useOpenCommand();
  const tasks = useContext(TasksContext);
  const via = useContext(NameVia)(row.via);
  const failed = row.error !== undefined && (
    <TurnFailure
      outcome={row.failure ?? { error: row.error, code: "", providerName: "" }}
      // With nothing shown, no footer says where its requests left from.
      via={row.entries.length === 0 ? via : undefined}
    />
  );
  const note = row.note && <NodeNote note={row.note} />;
  // A turn that failed before its agent showed anything is only why.
  if ((failed || note) && row.entries.length === 0) return failed || note;
  const running = row.state === "running";
  const stopped = row.state === "stopped";
  const answer = running ? "" : answerText(row.entries);
  const ended =
    row.endedMs ??
    endedAt(row.entries) ??
    (row.startedMs !== undefined && row.durationMs !== undefined
      ? row.startedMs + row.durationMs
      : undefined);
  const models = (row.usage?.models ?? []).map(modelLabel);
  const read = running ? [] : sources(row.entries);
  const at = onFork && forkPoint(row);
  const time = ended !== undefined && (
    <AgentTurnFact tooltip={fullDate(ended)}>
      <time dateTime={new Date(ended).toISOString()}>{clock(ended)}</time>
    </AgentTurnFact>
  );
  return (
    <Message>
      <MessageContent>
        <AgentTurn
          labels={turnLabels()}
          id={row.id}
          status={row.state}
          parts={timedSteers(
            parts(
              row.entries,
              running,
              stopped || row.state === "error",
              asking,
              tasks,
              row.recordId,
            ),
            new Map(
              row.entries.flatMap((e) =>
                e.kind === "message" && e.steer && e.timeMs !== undefined ? [[e.id, e.timeMs]] : [],
              ),
            ),
            row.startedMs ?? since,
            running ? undefined : ended,
          )}
          kinds={kinds}
          startedAt={running ? since : undefined}
          connection={running ? connection : undefined}
          {...(show
            ? {
                onExpand: (call: AgentToolCall) => {
                  const task = openCommand && backgroundCommand(row.entries, call.id);
                  if (task) return openCommand(task, call.command ?? "");
                  const page = pageOf(call);
                  if (page) show(page);
                },
              }
            : {})}
          {...(row.durationMs !== undefined ? { duration: duration(row.durationMs) } : {})}
        />
        {read.length > 0 && <Sources sources={read} />}
        {failed}
        {note}
        {!running && (
          <AgentTurnFooter visibility={last ? "always" : "hover"}>
            {answer && (
              <CopyButton
                value={answer}
                labels={
                  {
                    copy: t("turn.copy"),
                    copied: t("turn.copied"),
                    failed: t("copy.failed"),
                  } satisfies CopyButtonLabels
                }
              />
            )}
            {at && (
              <AgentTurnMore label={t("turn.more")}>
                <DropdownMenuItem onClick={() => onFork?.(at)}>
                  <HugeiconsIcon icon={GitForkIcon} strokeWidth={2} />
                  {t("turn.fork")}
                </DropdownMenuItem>
              </AgentTurnMore>
            )}
            {((stopped && row.byYou) || time || row.usage || via) && (
              <AgentTurnInfo
                detailsLabel={t("turn.details")}
                {...(row.usage || row.startedMs !== undefined || via
                  ? { details: <TurnDetails row={row} via={via} /> }
                  : {})}
              >
                {stopped && row.byYou && t("turn.stoppedByYou")}
                {via && <RouteFact via={via} />}
                {/* Each fact says more on hover, as the time does: pressed,
                    they all open the details. */}
                {models.length > 0 && (
                  <AgentTurnFact tooltip={(row.usage?.models ?? []).join(", ")}>
                    {models.join(", ")}
                  </AgentTurnFact>
                )}
                {row.durationMs !== undefined &&
                  (row.startedMs !== undefined ? (
                    <AgentTurnFact tooltip={`${t("turn.started")} ${fullDate(row.startedMs)}`}>
                      {duration(row.durationMs)}
                    </AgentTurnFact>
                  ) : (
                    duration(row.durationMs)
                  ))}
                {time}
              </AgentTurnInfo>
            )}
          </AgentTurnFooter>
        )}
      </MessageContent>
    </Message>
  );
});

// Sources are the sites a turn read pages of, each opening the first page
// read there.
function Sources({ sources }: { sources: Source[] }) {
  return (
    <ChipList aria-label={t("turn.sources")}>
      {sources.map((s) => (
        <li key={s.host}>
          <a
            href={s.url}
            target="_blank"
            rel="noreferrer"
            title={s.url}
            className={chipVariants({ variant: "outline", size: "md" })}
          >
            <SiteIcon host={s.host} />
            <span className="truncate">{s.host}</span>
          </a>
        </li>
      ))}
    </ChipList>
  );
}

const seconds = dateTimeFormat({ timeStyle: "medium" });

// TurnDetails are a turn's numbers, in its footer's card: which models
// answered, when it started and how long it took; what its requests used
// and cost.
function TurnDetails({ row, via }: { row: Row & { kind: "turn" }; via: ViaName | undefined }) {
  const u = row.usage;
  const models = (u?.models ?? []).map(modelLabel);
  return (
    <>
      <AgentTurnDetails>
        {via && (
          <AgentTurnDetail label={t("turn.via")}>
            <TurnRoute via={via} />
          </AgentTurnDetail>
        )}
        {models.length > 0 && (
          <AgentTurnDetail label={t("usage.model")}>{models.join(", ")}</AgentTurnDetail>
        )}
        {row.startedMs !== undefined && (
          <AgentTurnDetail label={t("turn.started")}>{seconds(row.startedMs)}</AgentTurnDetail>
        )}
        {row.durationMs !== undefined && (
          <AgentTurnDetail label={t("turn.took")}>{duration(row.durationMs)}</AgentTurnDetail>
        )}
      </AgentTurnDetails>
      {u && (
        <AgentTurnDetails>
          <AgentTurnDetail
            label={t("usage.input")}
            {...(u.cacheRead > 0 ? { note: t("turn.cached", { n: tokens(u.cacheRead) }) } : {})}
          >
            {tokens(u.input)}
          </AgentTurnDetail>
          {u.cacheWrite > 0 && (
            <AgentTurnDetail label={t("usage.cacheWrite")}>{tokens(u.cacheWrite)}</AgentTurnDetail>
          )}
          <AgentTurnDetail label={t("usage.output")}>{tokens(u.output)}</AgentTurnDetail>
          <AgentTurnDetail label={t("usage.cost")} note={costNote(u)}>
            {u.unpriced === u.requests ? t("turn.unpriced") : money(u.cost)}
          </AgentTurnDetail>
        </AgentTurnDetails>
      )}
    </>
  );
}

// NoticeError is an error the agent reported: its first line says what
// went wrong, the rest what it means.
function NoticeError({ text }: { text: string }) {
  const [title = "", ...rest] = privateText(text, useMasking()).trim().split("\n");
  const more = rest.join("\n").trim();
  return (
    <MessageError
      title={<span className="wrap-anywhere">{title}</span>}
      {...(more
        ? { description: <span className="wrap-anywhere whitespace-pre-wrap">{more}</span> }
        : {})}
    />
  );
}

// PendingTurn is a turn the agent has shown nothing of yet.
export function PendingTurn({ since }: { since: number | undefined }) {
  return (
    <Message>
      <MessageContent>
        <AgentTurn
          labels={turnLabels()}
          id="pending"
          status="running"
          parts={[]}
          startedAt={since}
        />
      </MessageContent>
    </Message>
  );
}

function RouteFact({ via }: { via: ViaName }) {
  const where = useMasking() ? via.masked.full : via.full;
  return (
    <AgentTurnFact tooltip={t("turn.viaTooltip", { where })}>
      <Masked value={via.short} replacement={via.masked.short} />
    </AgentTurnFact>
  );
}

// costNote says what a turn's cost leaves out and why, what of it is
// estimated, and whether it is as priced when the turn ended.
function costNote(u: TurnUsage): string {
  const parts = [
    u.unpriced === u.requests
      ? whyText(u.why)
      : u.unpriced > 0
        ? t("usage.unpricedCount", { n: formatNumber(u.unpriced), why: whyText(u.why) })
        : "",
    u.estimated > 0 ? t("usage.estimatedPart", { amount: money(u.estimated) }) : "",
    u.snapshot ? t("turn.pricedAtEnd") : "",
  ].filter(Boolean);
  return parts.length > 0 ? parts.join(" · ") : t("turn.estimate");
}
