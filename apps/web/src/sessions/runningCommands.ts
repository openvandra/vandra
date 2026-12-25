import type { Row } from "@openvandra/keywire/state";
import { type CommandPort, decodeAgentProcess, type Session, ToolKind } from "@vandra/app";
import { byTitle } from "./latestSearch.ts";
import { inLists, sessionTitle } from "./projects.ts";

export interface RunningCommand {
  session: string;
  task: string;
  title: string;
  conversation: string;
  cwd: string;
  since: number;
  ports: number[];
}

// Each task belongs to its session, even when another agent uses the same
// task id. Keep the worktree's own directory on a project's page.
export function runningCommands(
  sessions: Session[],
  text: string,
  processes: readonly Row[] = [],
): RunningCommand[] {
  const rows = new Map(processes.map((row) => [row.id, row]));
  const commands: RunningCommand[] = [];
  for (const s of sessions) {
    if (!inLists(s) || s.nativeTerminal) continue;
    if (!s.background.length) continue;
    const row = rows.get(s.id);
    const ports = row ? decodeAgentProcess(row.data).commandPorts : [];
    for (const b of s.background) {
      if (b.kind !== ToolKind.EXECUTE || !b.task) continue;
      commands.push({
        session: s.id,
        task: b.task,
        title: b.title || b.task,
        conversation: sessionTitle(s),
        cwd: s.cwd,
        since: Number(b.sinceMs),
        ports: portsOf(ports, b.task),
      });
    }
  }
  return byTitle(
    commands,
    text,
    (c) => `${c.title}\n${c.cwd}\n${c.conversation}\n${c.ports.join(" ")}`,
  ).sort((a, b) => b.since - a.since);
}

export function portsOf(ports: CommandPort[], task: string): number[] {
  return ports.filter((p) => p.task === task).map((p) => p.port);
}

export function portLabel(ports: number[]): string {
  if (!ports.length) return "";
  return ports.length === 1 ? `TCP ${ports[0]}` : `TCP ${ports[0]} +${ports.length - 1}`;
}
