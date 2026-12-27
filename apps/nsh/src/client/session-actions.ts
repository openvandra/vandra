import { parseUri, type Session, SessionState, type Turn, turnId } from "@vandra/app";

export const archivable = (session?: Session) => session?.state === SessionState.IDLE;
export const fitsTitle = (title: string) =>
  title !== "" && new TextEncoder().encode(title).length <= 200;

// hasListedDescendants reports whether session id has any listed descendant on
// the same Node (traversing archived intermediate sessions too). Nodes before
// 0.2.105 silently archive resting descendants on session.archive without
// asking, so nsh refuses archiving a parent until its children are archived.
export function hasListedDescendants(sessions: readonly Session[], id: string): boolean {
  const children = new Map<string, Session[]>();
  for (const session of sessions) {
    if (!session.parent) continue;
    let parentId: string | undefined;
    try {
      const uri = parseUri(session.parent);
      if (uri.kind === "session" && uri.session) parentId = uri.session;
    } catch {
      continue;
    }
    if (!parentId || parentId === session.id) continue;
    const list = children.get(parentId) ?? [];
    list.push(session);
    children.set(parentId, list);
  }
  const seen = new Set<string>([id]);
  const stack = [...(children.get(id) ?? [])];
  while (stack.length > 0) {
    const child = stack.pop()!;
    if (seen.has(child.id)) continue;
    seen.add(child.id);
    if (!child.unlisted) return true;
    for (const next of children.get(child.id) ?? []) stack.push(next);
  }
  return false;
}

export type RecoveryAction = "retry" | "cancel-retry" | "take-over";

export function requireRecovery(session: Session | undefined, action: RecoveryAction): string {
  if (!session) throw new Error("Open a conversation first.");
  if (action === "take-over" ? !session.elsewhere : !session.retry)
    throw new Error("This action is no longer available.");
  return session.id;
}

// Match the web terminal command; copying never executes it.
export function resumeCommand(session: Pick<Session, "cwd" | "native">, template?: string): string {
  if (!template || !session.native) return "";
  const quote = (value: string) =>
    /^[\w./@:=+-]+$/.test(value) ? value : `'${value.replaceAll("'", "'\\''")}'`;
  return `cd ${quote(session.cwd)} && ${template.replaceAll("{id}", quote(session.native))}`;
}

export function runningSince(
  session: Session | undefined,
  turns: readonly Turn[],
): number | undefined {
  if (!session || session.state === SessionState.IDLE || session.turns === 0n) return;
  const turn = turns.find((record) => record.id === turnId(session.turns));
  return turn && !turn.outcome && turn.startedMs ? Number(turn.startedMs) : undefined;
}
