import type { Agent, Session } from "@vandra/app";

// compactAction says whether a session offers compacting its context: its
// agent can, and there is a context to compact. While a turn runs it
// queues.
export function compactAction(session: Session, agent: Agent | undefined) {
  const visible = agent?.compact === true && session.native !== "" && !session.elsewhere;
  return { visible, enabled: visible };
}

// compactText is what a queued compaction is when put back in the
// composer: the Node takes it as a compaction again.
export const compactText = "/compact";
