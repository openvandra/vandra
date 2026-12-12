import { type Session, ToolKind } from "@vandra/app";
import { byTitle } from "./latestSearch.ts";
import { inLists, sessionTitle } from "./projects.ts";

export interface RunningCommand {
  session: string;
  task: string;
  title: string;
  conversation: string;
  cwd: string;
  since: number;
}

// Each task belongs to its session, even when another agent uses the same
// task id. Keep the worktree's own directory on a project's page.
export function runningCommands(sessions: Session[], text: string): RunningCommand[] {
  const commands: RunningCommand[] = [];
  for (const s of sessions) {
    if (!inLists(s) || s.nativeTerminal) continue;
    for (const b of s.background) {
      if (b.kind !== ToolKind.EXECUTE || !b.task) continue;
      commands.push({
        session: s.id,
        task: b.task,
        title: b.title || b.task,
        conversation: sessionTitle(s),
        cwd: s.cwd,
        since: Number(b.sinceMs),
      });
    }
  }
  return byTitle(commands, text, (c) => `${c.title}\n${c.cwd}\n${c.conversation}`).sort(
    (a, b) => b.since - a.since,
  );
}
