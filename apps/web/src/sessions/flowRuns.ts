import type { Session } from "@vandra/app";

export function flowRuns(sessions: readonly Session[]) {
  return sessions
    .filter((s) => s.promptFlow && !s.unlisted)
    .sort((a, b) => Number(b.createdMs - a.createdMs) || a.id.localeCompare(b.id));
}
