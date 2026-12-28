import { MessageStatus, type Session, ToolKind } from "@vandra/app";

// WorkItem is something a conversation left going: since when, if known.
export interface WorkItem {
  id: string;
  title: string;
  // uri names the session it is, or waits on, if any.
  uri?: string;
  // task names a background task as its agent does, if it is one.
  task?: string;
  since?: number;
}

// BackgroundWork is what a conversation has going besides its turn: the
// subagents and sessions it started that still work, the sessions it asked
// that have not answered, and its commands left running.
export interface BackgroundWork {
  subagents: WorkItem[];
  waiting: WorkItem[];
  commands: WorkItem[];
}

const since = (ms: bigint) => (ms ? { since: Number(ms) } : {});

// backgroundWork is what s has going, as the Node says.
export function backgroundWork(s: Pick<Session, "background" | "asks">): BackgroundWork {
  const out: BackgroundWork = { subagents: [], waiting: [], commands: [] };
  for (const b of s.background) {
    const item = { id: b.call, title: b.title, ...since(b.sinceMs) };
    if (b.kind === ToolKind.DELEGATE) out.subagents.push(item);
    else out.commands.push({ ...item, task: b.task });
  }
  for (const a of s.asks) {
    if (a.status !== MessageStatus.QUEUED && a.status !== MessageStatus.DELIVERED) continue;
    const item = {
      id: a.message,
      title: a.target?.title || a.target?.uri || "",
      ...(a.target?.uri ? { uri: a.target.uri } : {}),
      ...since(a.sinceMs),
    };
    (a.started ? out.subagents : out.waiting).push(item);
  }
  return out;
}

// workCount is how many things are going.
export const workCount = (w: BackgroundWork) =>
  w.subagents.length + w.waiting.length + w.commands.length;
