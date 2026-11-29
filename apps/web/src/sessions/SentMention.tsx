import { usageId } from "@vandra/app";
import { useContext } from "react";
import { ConversationStatusMark } from "@/components/agent-app/conversation-status";
import { HoverCard, HoverCardContent, HoverCardTrigger } from "@/components/ui/hover-card";
import { MessageMention } from "@/components/user-message";
import { t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import { MentionHere, MentionLook } from "./MentionLook.tsx";
import { relative } from "./PastSessions.tsx";
import { projectDir, sessionStatus, sessionTitle, waitingSessions } from "./projects.ts";
import { mentionTag, nodeOf } from "./refMentions.ts";
import { navigate } from "./route.ts";
import { projectOf } from "./startSuggestions.ts";
import { BridgeNodes } from "./useBridging.ts";

// SentMention is a mention in a sent message or a reply: a tag, or a
// vandra:// link whose words are label. A conversation mirrored here opens
// on a click and shows where it stands now on hover; any other mention
// is only its chip, as it was written.
export function SentMention({ id, label = "" }: { id: string; label?: string }) {
  const { nodes, models, network } = useContext(BridgeNodes);
  const here = useContext(MentionHere);
  const chip = <MentionLook id={id} label={label} />;
  const u = mentionTag(id, label)?.uri;
  const on =
    u?.kind === "session"
      ? nodeOf(
          nodes.map((n) => n.entry),
          network,
          u,
        )
      : undefined;
  const model = on && models.get(on.key);
  const session = u && model?.sessions.find((s) => s.id === u.session);
  if (!on || !model || !session) return <MessageMention>{chip}</MessageMention>;
  // A session is never unread to its Node: that is the reader's own mark.
  const status = sessionStatus(session, waitingSessions(model.requests)) as
    | Exclude<ReturnType<typeof sessionStatus>, "unread">
    | undefined;
  const used = session.native ? model.usage.get(usageId(session.agent, session.native)) : undefined;
  const active = Math.max(Number(session.createdMs), Number(used?.updatedMs ?? 0n));
  const cwd = !session.scratch && !session.home ? projectDir(session) : "";
  const where = [cwd && projectOf(cwd, model.projects), on.key !== here && on.name]
    .filter(Boolean)
    .join(" · ");
  return (
    <HoverCard>
      <HoverCardTrigger
        render={
          <MessageMention
            onClick={() => navigate({ kind: "conversation", id: session.id, node: on.key })}
          />
        }
      >
        {chip}
      </HoverCardTrigger>
      <HoverCardContent className="flex w-72 flex-col gap-1">
        <div className="flex items-start gap-2 font-medium">
          <span className="flex h-5 shrink-0 items-center text-muted-foreground *:size-4">
            {agentIcon(session.agent)}
          </span>
          <span className="line-clamp-2">{sessionTitle(session)}</span>
        </div>
        {where && <div className="ps-6 text-muted-foreground text-xs">{where}</div>}
        <div className="flex items-center gap-2 ps-6 text-muted-foreground text-xs">
          {status && <ConversationStatusMark status={status} label={t(`projects.${status}`)} />}
          {status && <span>{t(`projects.${status}`)}</span>}
          {active > 0 && <span>{relative(active)}</span>}
        </div>
      </HoverCardContent>
    </HoverCard>
  );
}
