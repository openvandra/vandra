import { type Request, type Session, type SessionUsage, usageId } from "@vandra/app";
import { AgentAppConversationList } from "@/components/agent-app/agent-app-project";
import { MaskedFolder, MaskedTitle, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import { relative } from "./PastSessions.tsx";
import {
  listedTitle,
  projectDir,
  sessionHeading,
  sessionStatus,
  waitingSessions,
  worktreeLabel,
} from "./projects.ts";
import { dayOf, money, type Spent, total } from "./usage.ts";

export type ConversationRow = {
  session: Session;
  // A session is never unread to its Node: that is the reader's own mark.
  status: Exclude<ReturnType<typeof sessionStatus>, "unread">;
  active: number;
  spent: Spent | undefined;
};

// conversationRows are sessions as a page lists them, the latest active first.
export function conversationRows(
  sessions: Session[],
  requests: Request[],
  usage: Map<string, SessionUsage>,
): ConversationRow[] {
  const waiting = waitingSessions(requests);
  return sessions
    .map((session) => {
      const used = session.native ? usage.get(usageId(session.agent, session.native)) : undefined;
      return {
        session,
        status: sessionStatus(session, waiting) as ConversationRow["status"],
        active: Math.max(Number(session.createdMs), Number(used?.updatedMs ?? 0n)),
        spent: used ? total(used.models) : undefined,
      };
    })
    .sort((a, b) => b.active - a.active);
}

// conversationDays splits the rows that need nothing of the reader by the
// day they were last active.
export function conversationDays(rows: ConversationRow[], now: number) {
  const today = dayOf(now);
  const yesterday = dayOf(today - 1);
  return [
    { title: t("project.today"), rows: rows.filter((r) => !r.status && r.active >= today) },
    {
      title: t("project.yesterday"),
      rows: rows.filter((r) => !r.status && r.active < today && r.active >= yesterday),
    },
    { title: t("project.earlier"), rows: rows.filter((r) => !r.status && r.active < yesterday) },
  ].filter((day) => day.rows.length > 0);
}

// ConversationLines are conversations as agentui lists them: where each
// is, if asked, its worktree, cost and when it was last active in columns
// lined up across the rows; its status at its end.
export function ConversationLines({
  rows,
  href,
  now,
  place,
}: {
  rows: ConversationRow[];
  href: (session: string) => string;
  now: number;
  // place names where a conversation is, on a page of more than one place.
  place?: (row: ConversationRow) => string;
}) {
  const masked = useMasking();
  return (
    <AgentAppConversationList
      quiet
      density="compact"
      metaAlign={[...(place ? ["start" as const] : []), "start", "end", "end"]}
      // Narrowing, the branch goes first, then the place, then the cost:
      // the title and when keep their room.
      metaHideBelow={[...(place ? ["2xl" as const] : []), "3xl", "xl", undefined]}
      conversations={rows.map((row) => ({
        id: row.session.id,
        title: listedTitle(row.session, masked),
        titleContent: masked ? <MaskedTitle {...sessionHeading(row.session)} /> : undefined,
        icon: agentIcon(row.session.agent),
        ...(row.status ? { status: row.status } : {}),
        meta: [
          ...(place
            ? [<MaskedFolder key="project" name={place(row)} path={projectDir(row.session)} />]
            : []),
          worktreeLabel(row.session) ? (masked ? "***" : worktreeLabel(row.session)) : null,
          row.spent ? money(row.spent.cost) : null,
          relative(row.active, now),
        ],
      }))}
      href={(target) => ("conversation" in target ? href(target.conversation) : undefined)}
    />
  );
}
