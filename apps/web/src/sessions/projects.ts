import { create } from "@bufbuild/protobuf";
import {
  type Project as NodeProject,
  type PastSession,
  PastSessionSchema,
  type Request,
  type Session,
  SessionState,
  TurnStatus,
} from "@vandra/app";
import type { AppConversation, AppSidebarProject } from "@/components/agent-app/agent-app-sidebar";
import { childSummary } from "@/components/agent-app/child-fold";
import type { ConversationStatus } from "@/components/agent-app/conversation-status";
import { maskFolder, maskText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import { listedParents, mapTree } from "./conversationTree.ts";
import { subagentOfRow } from "./subagents.ts";

// A project is the directory sessions run in: Vandra's own notion, so
// removing one never touches the directory. It always has its
// conversations, if none.
export type Project = AppSidebarProject & { conversations: AppConversation[] };

export function sessionStatus(s: Session, waiting: Set<string>): ConversationStatus | undefined {
  if (waiting.has(s.id) || s.watches.some((w) => w.attention)) return "waiting";
  // A task its agent left running is work still under way, though no
  // turn runs: the conversation shows it running, and so does its row.
  if (sessionRunning(s) || s.background.length > 0 || s.watches.some((w) => w.hold))
    return "running";
  if (s.lastTurn?.status === TurnStatus.FAILED) return "error";
  return undefined;
}

// sessionRunning is a session in a turn, here or in another client.
export const sessionRunning = (s: Session) =>
  s.state === SessionState.RUNNING ||
  s.state === SessionState.CANCELLING ||
  Boolean(s.elsewhere?.busy);

export function sessionTitle(s: Session): string {
  return sessionHeading(s).title;
}

// Keep the directory context until the terminal's generated title can be
// masked. The last component alone might be a home directory username.
export function sessionHeading(s: Session): { title: string; maskedTitle?: string } {
  if (s.nativeTerminal && !s.named && !s.native) {
    const checkout =
      s.branch || s.cwd.split(/[\\/]/).filter(Boolean).at(-1) || t("session.untitled");
    const suffix = ` · ${s.id.slice(0, 6)}`;
    const title = checkout + suffix;
    return s.branch ? { title } : { title, maskedTitle: maskFolder(checkout, s.cwd) + suffix };
  }
  return { title: s.title || t("session.untitled") };
}

// waitingSessions is the sessions with a request no one has answered.
export const waitingSessions = (requests: Request[]) =>
  new Set(requests.filter((r) => !r.answer).map((r) => r.sessionId));

type Placed = { cwd: string; checkout: string };

// projectDir is the project a session, or a past one, belongs to: a git
// worktree's main checkout, so a repository's worktrees share it, or else
// its own directory.
export const projectDir = (x: Placed) => x.checkout || x.cwd;

// worktreeLabel names the worktree a session ran in, if it ran in one: by
// its branch, or else its directory.
export const worktreeLabel = (x: Placed & { branch: string }) =>
  !x.checkout
    ? ""
    : x.branch || t("worktree.label", { name: x.cwd.split(/[/\\]/).at(-1) ?? x.cwd });

export function listedTitle(s: Session, masked: boolean) {
  const { title, maskedTitle } = sessionHeading(s);
  return masked ? (maskedTitle ?? maskText(title)) : title;
}

export function conversationOf(s: Session, waiting: Set<string>, masked = false): AppConversation {
  const status = sessionStatus(s, waiting);
  const where = worktreeLabel(s);
  return {
    id: s.id,
    title: listedTitle(s, masked),
    running: sessionRunning(s),
    // Its agent's mark, in the column of the projects' folders.
    icon: agentIcon(s.agent),
    ...(status ? { status } : {}),
    ...(where ? { description: masked ? "***" : where } : {}),
  };
}

// nestUnder puts each row under the row of the session it was started
// from, where that is among rows too, as deep as they were started, in
// whichever of the lists it is: a session started in another project
// still sits under its starter. parentOf names that row's id; rows keep
// their lists' order, children in rank's, else as they come in the lists.
export function nestUnder(
  lists: AppConversation[][],
  parentOf: (id: string) => string | undefined,
  rank?: (id: string) => number,
): AppConversation[][] {
  const byId = new Map(
    lists.flat().map((r) => [r.id, { ...r, children: [] as AppConversation[] }]),
  );
  const parents = listedParents(new Set(byId.keys()), parentOf);
  const tops = lists.map((rows) =>
    rows.flatMap((r) => {
      const row = byId.get(r.id)!;
      const id = parents.get(r.id);
      const parent = id === undefined ? undefined : byId.get(id);
      if (!parent) return [row];
      parent.children.push(row);
      return [];
    }),
  );
  for (const row of byId.values())
    if (!row.children.length) delete (row as AppConversation).children;
    else if (rank) row.children.sort((a, b) => rank(a.id) - rank(b.id));
  return tops;
}

// placeChildren marks each row nested under a row of another place (a
// project, or none) with its own: under its starter it is out of its
// project's list, so its row has to say where it runs.
export function placeChildren(
  rows: AppConversation[],
  placeOf: (id: string) => string,
  mark: (row: AppConversation, place: string) => AppConversation,
): AppConversation[] {
  return mapTree(rows, (row, children) => {
    if (!children.length) return row;
    const here = placeOf(row.id);
    return {
      ...row,
      children: children.map((child) => {
        const place = placeOf(child.id);
        return place === here ? child : mark(child, place);
      }),
    };
  });
}

// emptiedByNesting says whether a project not added is left with none of
// the conversations it was listed for, each now under the one it was
// started from: it stands for nothing of its own.
export const emptiedByNesting = (
  before: AppConversation[],
  after: AppConversation[],
  added: boolean,
) => !added && before.length > 0 && after.length === 0;

// Keep active and selected native subagents separate from session counts.
export function fewerChildren(rows: AppConversation[], current?: string): AppConversation[] {
  return mapTree(rows, (row, children) => {
    if (!children.length) return row;
    const kept = children.flatMap((child) => {
      if (!subagentOfRow(child.id)) return [child];
      return child.status !== undefined || child.id === current ? [{ ...child, inline: true }] : [];
    });
    // Open the selected conversation itself by default, as well as its ancestors.
    const summary = childSummary(kept, current);
    summary.current ||= row.id === current;
    return { ...row, children: kept, summary };
  });
}

const newestFirst = (sessions: Session[]) =>
  [...sessions].sort((a, b) => Number(b.createdMs - a.createdMs));

// inNoProject says whether a session is in no project: in a directory the
// Node made for it, or in the user's home directory, where one goes for
// work that is in none.
const inNoProject = (s: Session) => s.scratch || s.home;

// inLists says whether session s is among the conversations: neither
// opened only to read nor closed.
export const inLists = (s: Session) => !s.unlisted;

// unlistedOf are the ids of the sessions out of the lists, which their past
// entries stand for.
export const unlistedOf = (sessions: Session[]) =>
  new Set(sessions.filter((s) => s.unlisted).map((s) => s.id));

// Running sessions need confirmation before stopping and archiving.
export const archivable = (s?: Session) =>
  !!s && (s.state === SessionState.IDLE || sessionRunning(s));

// withArchived is past with the sessions archived that no past entry
// stands for, the agent having no record of them, each as one: they are
// found there as the others are. One in no project is at home.
export const withArchived = (past: PastSession[], sessions: Session[]) => [
  ...past,
  ...sessions
    .filter((s) => s.unlisted && !s.native)
    .map((s) =>
      create(PastSessionSchema, {
        id: `session:${s.id}`,
        agent: s.agent,
        cwd: s.cwd,
        title: s.title,
        updatedMs: s.createdMs,
        session: s.id,
        checkout: s.checkout,
        home: s.home || s.scratch,
      }),
    ),
];

// looseOf lists the listed sessions in no project, newest first.
export const looseOf = (sessions: Session[], waiting: Set<string>): AppConversation[] =>
  newestFirst(sessions.filter((s) => inNoProject(s) && inLists(s))).map((s) =>
    conversationOf(s, waiting),
  );

// projectsOf groups sessions, added directories and, with past, agent
// history by project, with listed sessions newest first. A directory
// removed from the sidebar stays out of it, its conversations with it,
// until one is started there or runs again, and then stays; with past,
// every project known, it is in. The latest activity comes first.
export function projectsOf(
  sessions: Session[],
  waiting: Set<string>,
  added: NodeProject[] = [],
  past?: PastSession[],
): Project[] {
  const byDir = new Map<string, { active: bigint; sessions: Session[] }>();
  const at = (dir: string) => {
    const p = byDir.get(dir) ?? { active: 0n, sessions: [] };
    byDir.set(dir, p);
    return p;
  };
  const removedAt = new Map(added.filter((p) => p.hidden).map((p) => [p.path, p.addedMs]));
  const offSidebar = (s: Session) => {
    const at = past ? undefined : removedAt.get(projectDir(s));
    const busy = sessionStatus(s, waiting);
    return (
      at !== undefined &&
      s.activeMs <= at &&
      s.createdMs <= at &&
      busy !== "running" &&
      busy !== "waiting"
    );
  };
  for (const s of newestFirst(
    sessions.filter((s) => !inNoProject(s) && inLists(s) && !offSidebar(s)),
  )) {
    const p = at(projectDir(s));
    p.sessions.push(s);
    if (s.createdMs > p.active) p.active = s.createdMs;
  }
  for (const { path, addedMs, hidden } of added) {
    if (hidden && !past) continue;
    const p = at(path);
    if (addedMs > p.active) p.active = addedMs;
  }
  // Native history also contains the Node's no-project sessions, even
  // unlisted ones; neither their directories nor their bindings are projects.
  const scratch = sessions.filter((s) => s.scratch);
  const scratchDirs = new Set(scratch.map((s) => s.cwd));
  const scratchIds = new Set(scratch.map((s) => s.id));
  for (const h of past ?? []) {
    const dir = projectDir(h);
    if (
      !h.cwd ||
      h.gone ||
      h.home ||
      scratchDirs.has(h.cwd) ||
      scratchDirs.has(dir) ||
      scratchIds.has(h.session)
    )
      continue;
    const p = at(dir);
    if (h.updatedMs > p.active) p.active = h.updatedMs;
  }
  return [...byDir]
    .sort(([, a], [, b]) => (b.active > a.active ? 1 : b.active < a.active ? -1 : 0))
    .map(([path, p]) => ({
      id: path,
      path,
      conversations: p.sessions.map((s) => conversationOf(s, waiting)),
    }));
}

const latestFirst = (past: PastSession[], unlisted: Set<string>) =>
  past
    .filter((h) => !h.session || unlisted.has(h.session))
    .sort((a, b) => Number(b.updatedMs - a.updatedMs));

// pastIn lists what the agents did in project dir, its worktrees too, that
// no listed session goes on with, the latest first.
export const pastIn = (past: PastSession[], dir: string, unlisted = new Set<string>()) =>
  latestFirst(
    past.filter((h) => !h.home && projectDir(h) === dir),
    unlisted,
  );

// pastAtHome lists the same of what the agents did in the home directory.
export const pastAtHome = (past: PastSession[], unlisted = new Set<string>()) =>
  latestFirst(
    past.filter((h) => h.home),
    unlisted,
  );

// pastWithoutDirectory belongs to the machine, not to an invented project.
export const pastWithoutDirectory = (past: PastSession[], unlisted = new Set<string>()) =>
  latestFirst(
    past.filter((h) => !h.cwd && !h.home),
    unlisted,
  );

// maxTitleBytes is how long, in UTF-8, the Node takes a session's title.
const maxTitleBytes = 200;
const utf8 = new TextEncoder();

// resumeCommand is what goes on with session s in its agent's own
// terminal interface, from its directory, if the agent has one.
export function resumeCommand(s: Session, resume: string | undefined): string {
  if (!resume || !s.native) return "";
  return `cd ${shellQuote(s.cwd)} && ${resume.replaceAll("{id}", shellQuote(s.native))}`;
}

const shellQuote = (s: string) =>
  /^[\w./@:=+-]+$/.test(s) ? s : `'${s.replaceAll("'", "'\\''")}'`;

// fitsTitle says whether the Node takes title, already trimmed.
export const fitsTitle = (title: string) =>
  title !== "" && utf8.encode(title).length <= maxTitleBytes;

// draftTitle names a session after the first line of its first message,
// cut to 80 characters and to what the Node takes.
export function draftTitle(text: string): string {
  const line = text.trim().split("\n", 1)[0] ?? "";
  const chars = [...line];
  if (chars.length <= 80 && utf8.encode(line).length <= maxTitleBytes) return line;
  let out = "";
  let bytes = utf8.encode("…").length;
  for (const c of chars.slice(0, 79)) {
    bytes += utf8.encode(c).length;
    if (bytes > maxTitleBytes) break;
    out += c;
  }
  return `${out}…`;
}
