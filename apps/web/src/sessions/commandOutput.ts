import { type CommandOutput, TaskStatus } from "@vandra/app";

// maxShown bounds what is kept of a command's output, in characters: past
// it, the earliest lines go.
export const maxShown = 256 * 1024;

// Followed is a background command as the Node says it stands, and what
// it printed so far, within maxShown.
export interface Followed {
  command: string;
  cwd: string;
  since?: number;
  ended: boolean;
  status: TaskStatus;
  exitCode?: number;
  endedAt?: number;
  recorded: boolean;
  stopRun?: string;
  text: string;
  // truncated says earlier output was left out.
  truncated: boolean;
  // decoder reads what was printed across the Node's messages, whose
  // bytes may split a character.
  decoder: TextDecoder;
}

// followed is prev with what message m said: its output after prev's,
// or in place of it where m starts again.
export function followed(prev: Followed | undefined, m: CommandOutput): Followed {
  const fresh = m.restart || !prev;
  const decoder = fresh ? new TextDecoder() : prev.decoder;
  let text = (fresh ? "" : prev.text) + decoder.decode(m.output, { stream: true });
  let truncated = fresh ? m.truncated : prev.truncated;
  if (text.length > maxShown) {
    const cut = text.length - maxShown;
    const line = text.indexOf("\n", cut);
    text = text.slice(line < 0 ? cut : line + 1);
    truncated = true;
  }
  return {
    command: m.command,
    cwd: m.cwd,
    ...(m.sinceMs ? { since: Number(m.sinceMs) } : {}),
    ended: m.ended,
    status: m.status,
    ...(m.exitCode !== undefined ? { exitCode: m.exitCode } : {}),
    ...(m.endedMs ? { endedAt: Number(m.endedMs) } : {}),
    recorded: m.recorded,
    ...(!m.ended && m.stopRun ? { stopRun: m.stopRun } : {}),
    text,
    truncated,
    decoder,
  };
}

// How a command that ended did.
export type Outcome = "running" | "exited" | "failed" | "stopped" | "ended";

export function outcome(f: Followed): Outcome {
  if (!f.ended) return "running";
  switch (f.status) {
    case TaskStatus.COMPLETED:
      return f.exitCode !== undefined && f.exitCode !== 0 ? "failed" : "exited";
    case TaskStatus.FAILED:
      return "failed";
    case TaskStatus.STOPPED:
      return "stopped";
    default:
      return "ended";
  }
}

// elapsed is how long it ran, or has run by now.
export function elapsed(f: Followed, now: number): number | undefined {
  if (f.since === undefined) return undefined;
  const end = f.ended ? f.endedAt : now;
  return end === undefined ? undefined : Math.max(0, end - f.since);
}

// pageId names the panel's page of task of session.
export const commandPageId = (session: string, task: string) => `command:${session}:${task}`;

// commandTaskOf is the task a page of session's names, if it is one.
export function commandTaskOf(id: string, session: string): string | undefined {
  const prefix = `command:${session}:`;
  return id.startsWith(prefix) ? id.slice(prefix.length) : undefined;
}
