import {
  type Event,
  RequestKind,
  RequestOutcome,
  type Session,
  SessionState,
  type SessionUsage,
  type Turn,
  TurnEnd,
  TurnStatus,
} from "@vandra/app";
import { browserError, type ErrorSource, nodeError } from "./diagnosticErrors.ts";
import { type DiagnosticRefs, diagnosticLabels, diagnosticRefs } from "./diagnosticRefs.ts";

const windowMs = 5 * 60_000;
const clockSkewMs = 60_000;
const maxEvents = 32;
const maxBytes = 8192;

function buildVersion(value?: string) {
  return value && /^v?\d{1,4}\.\d{1,4}\.\d{1,6}$/.test(value) ? value : "unknown";
}

function turnResult(outcome: Turn["outcome"]) {
  const status = outcome ? (TurnStatus[outcome.status] ?? "unknown") : "started";
  const code =
    outcome?.status === TurnStatus.FAILED && outcome.code
      ? allowed(outcome.code, [
          "provider_unavailable",
          "model_unavailable",
          "bridge_unavailable",
          "earlier_work",
          "limit_reached",
        ])
      : "";
  const reason = outcome?.status === TurnStatus.FAILED ? nodeError(outcome.error) : "";
  return (code ? `${status} code=${code}` : status) + reason;
}

// Feed entries can carry prompts, file paths, identities and arbitrary
// error text. Only retain transitions that have a fixed vocabulary.
function transition({ payload }: Event) {
  switch (payload.case) {
    case "requestOpened":
      return `request opened ${RequestKind[payload.value.kind] ?? "unknown"}`;
    case "requestClosed":
      return `request closed ${RequestOutcome[payload.value.outcome] ?? "unknown"}`;
    case "sessionStatus": {
      const { running, quiet, retry } = payload.value;
      return `status running=${running} quiet=${quiet} retry=${retry}`;
    }
    case "sessionCompacted":
      return `compacted reattached=${payload.value.reattached}`;
    case "turnEnded": {
      const { outcome, retryAtMs, error } = payload.value;
      const reason = outcome === TurnEnd.FAILED ? nodeError(error) : "";
      return `turn ended ${TurnEnd[outcome] ?? "unknown"} retryScheduled=${retryAtMs > 0n}${reason}`;
    }
  }
}

function allowed(value: string, options: string[]) {
  return options.includes(value) ? value : "<custom>";
}

type Entry = { at: number; message: string; refs?: DiagnosticRefs; seq?: bigint };

export function diagnostics(now = Date.now) {
  const events: Entry[] = [];
  let view: Entry | undefined;
  let lastFailure: Entry | undefined;
  let recentTurns: Entry[] = [];
  function record(entry: Entry) {
    events.push(entry);
    if (events.length > maxEvents) {
      // A feed can replay earlier events after a reconnect.
      events.sort((a, b) => a.at - b.at);
      events.shift();
    }
  }
  return {
    error(error: unknown, source: ErrorSource, componentStack?: string) {
      if (lastFailure) record(lastFailure);
      lastFailure = { at: now(), message: `UI ${source} ${browserError(error, componentStack)}` };
    },
    nodeEvent(viewing: string | undefined, event: Event, nodeKey?: string) {
      if (!viewing || event.session !== viewing) return;
      const at = Number(event.atMs);
      const captured = now();
      if (at <= 0 || at < captured - windowMs || at > captured + clockSkewMs) return;
      const message = transition(event);
      if (!message) return;
      const { actor, payload, seq } = event;
      const request =
        payload.case === "requestOpened" || payload.case === "requestClosed"
          ? payload.value.request
          : undefined;
      const device = actor?.who.case === "device" ? actor.who.value : undefined;
      const refs = diagnosticRefs(nodeKey, viewing, request, device);
      if (
        seq > 0n &&
        refs.session &&
        events.some((e) => e.seq === seq && e.at === at && e.refs?.session === refs.session)
      )
        return;
      record({ at, message: `Node ${message}`, refs, seq });
    },
    conversation(
      session: Session,
      records: Turn[],
      usage: SessionUsage | undefined,
      requests: number,
      loading: boolean,
      environment: {
        nodeKey?: string | undefined;
        requestId?: string | undefined;
        nodeOS: string | undefined;
        nodeVersion: string | undefined;
        agentVersion: string | undefined;
        behind: boolean;
        requestKind?: string | undefined;
      },
    ) {
      const agent = allowed(session.agent, ["claude", "codex", "pi", "agy", "agy-acp", "omp"]);
      const permission = allowed(session.permission, [
        "default",
        "plan",
        "auto",
        "accept-edits",
        "acceptEdits",
        "bypassPermissions",
        "auto-edit",
        "dangerous",
        "full",
        "ask",
        "read-only",
        "workspace",
      ]);
      const model = allowed(session.model, ["opus", "sonnet", "haiku", "gpt-5", "qwen4-max"]);
      const context = usage ? `${usage.context}/${usage.window}` : "unknown";
      const state = SessionState[session.state] ?? "unknown";
      const nodeOS = allowed(environment.nodeOS ?? "unknown", [
        "linux",
        "macos",
        "windows",
        "android",
        "ios",
        "unknown",
      ]);
      const refs = diagnosticRefs(environment.nodeKey, session.id, environment.requestId);
      const info = [
        `View state=${state} agent=${agent}`,
        `provider=${session.provider ? "configured" : "own"} model=${model} permission=${permission}`,
        `context=${context} requests=${requests} loading=${loading} behind=${environment.behind}`,
        ...(environment.requestKind
          ? [
              `pending=${allowed(environment.requestKind, ["permission", "questions", "secret", "start"])}`,
            ]
          : []),
        `nodeOS=${nodeOS} nodeVersion=${buildVersion(environment.nodeVersion)}`,
        `agentVersion=${buildVersion(environment.agentVersion)}`,
        ...(session.lastTurn ? [`lastTurn=${turnResult(session.lastTurn)}`] : []),
      ].join(" ");
      // Keep one timestamped snapshot outside the rolling log. A burst of
      // errors must not push the last observed session out of its own report.
      if (
        view &&
        (view.message !== info ||
          view.refs?.session !== refs.session ||
          view.refs?.request !== refs.request)
      )
        record(view);
      view = { at: now(), message: info, refs };
      const turnRefs = diagnosticRefs(environment.nodeKey, session.id);
      recentTurns = records.slice(-maxEvents).map((turn) => ({
        refs: turnRefs,
        at: Number(turn.endedMs || turn.startedMs),
        message: `Node ${turn.compaction ? "compaction" : "turn"} ${turnResult(turn.outcome)}`,
      }));
    },
    report(platform: string, version?: string) {
      const at = now();
      const os = /Android|iPhone|iPad|Windows|Macintosh|Linux/.exec(platform)?.[0] ?? "unknown";
      const recent = (e: Entry) => e.at >= at - windowMs && e.at <= at + clockSkewMs;
      const labels = diagnosticLabels();
      const format = (e: Entry) => `${new Date(e.at).toISOString()} ${e.message}${labels(e.refs)}`;
      const snapshot = view && recent(view) ? [format(view)] : [];
      const header = [
        "Vandra diagnostics · redaction v4",
        `Captured ${new Date(at).toISOString()} OS=${os} version=${buildVersion(version)}`,
        ...snapshot,
        "Recent UI and Node events (5 minutes)",
      ].join("\n");
      // Budget the last crash first, then print the retained entries in
      // time order even if more events arrived after the view failed.
      const crash = lastFailure && recent(lastFailure) ? [lastFailure] : [];
      const lines = [...recentTurns, ...events]
        .filter(recent)
        .sort((a, b) => a.at - b.at)
        .slice(snapshot.length + crash.length - maxEvents);
      const encoder = new TextEncoder();
      let remaining = maxBytes - encoder.encode(header).length;
      const kept = [];
      for (const event of [...crash, ...lines.reverse()]) {
        const line = `\n${format(event)}`;
        remaining -= encoder.encode(line).length;
        if (remaining < 0) break;
        kept.push({ at: event.at, line });
      }
      return (
        header +
        kept
          .reverse()
          .sort((a, b) => a.at - b.at)
          .map((e) => e.line)
          .join("")
      );
    },
  };
}
export const pageDiagnostics = diagnostics();
