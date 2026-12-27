import type { Agent, Session } from "@vandra/app";

export function ownModelUnavailable(
  agent: Pick<Agent, "ownOff"> | undefined,
  provider: string,
  session?: Pick<Session, "elsewhere" | "removed">,
): boolean {
  return !!agent?.ownOff && !provider && !session?.elsewhere && !session?.removed;
}
