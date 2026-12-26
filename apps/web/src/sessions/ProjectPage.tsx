import { GitBranchIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import type {
  Agent,
  AppCommands,
  NodeIdentity,
  PastSession,
  Request,
  Session,
  SessionUsage,
} from "@vandra/app";
import { PROCESSES } from "@vandra/app";
import { useEffect, useState } from "react";
import { AgentAppPage, AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { projectNames } from "@/components/agent-app/project-picker";
import { Fact, FactList } from "@/components/stat";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { useCollection } from "../node/hooks.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { formatNumber } from "../shared/format.ts";
import { MaskedFolder, MaskedText, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { ConversationLines, conversationDays, conversationRows } from "./ConversationRows.tsx";
import { byTitle } from "./latestSearch.ts";
import { NodeName } from "./NodeLabel.tsx";
import { PageSearch } from "./PageSearch.tsx";
import { PastSessions } from "./PastSessions.tsx";
import { inLists, type Project, projectDir, sessionTitle } from "./projects.ts";
import { RunningCommandRows } from "./RunningCommandRows.tsx";
import { type RunningCommand, runningCommands } from "./runningCommands.ts";
import { compact, money, type Spent, tokens } from "./usage.ts";

// ProjectPage is what a project holds, over the composer that starts a
// conversation in it: its place and recent spend, the conversations that
// need the reader, the rest by day, then what the agents did here before.
export function ProjectPage({
  project,
  synced,
  sessions,
  requests,
  usage,
  spent,
  branch,
  startDefaults,
  machine,
  onCommand,
  href,
  past,
  agents,
  node,
  commands,
  client,
}: {
  project: Project;
  synced: boolean;
  sessions: Session[];
  requests: Request[];
  usage: Map<string, SessionUsage>;
  // spent is all the project's usage the Node keeps.
  spent: Spent | undefined;
  branch: string | undefined;
  // startDefaults says, and sets, what sessions agents start here run.
  startDefaults: React.ReactNode;
  // machine names the project's Node where there is more than one.
  machine: NodeIdentity | undefined;
  onCommand: (command: RunningCommand) => void;
  href: (session: string) => string;
  past: PastSession[];
  agents: Agent[];
  node?: string;
  commands: AppCommands;
  client: Remote;
}) {
  // What the agents did here may have changed since the Node last looked.
  useEffect(() => {
    void commands.refreshHistory();
  }, [commands]);
  const [now] = useState(() => Date.now());
  const masked = useMasking();
  const [text, setText] = useState("");
  const listed = sessions.filter(
    (s) => inLists(s) && !s.home && !s.scratch && projectDir(s) === project.path,
  );
  const rows = conversationRows(listed, requests, usage);
  const processes = useCollection(client, PROCESSES);
  const background =
    synced && client.state === "connected" ? runningCommands(listed, text, processes) : [];
  // What is shown of them, and of the history, while a search is typed.
  const shownRows = byTitle(rows, text, (r) => sessionTitle(r.session));
  const shownPast = byTitle(past, text, (p) => p.title || t("session.untitled"));
  const pressing = shownRows.filter((r) => r.status);
  const days = conversationDays(shownRows, now);
  // Every conversation here counts, those only in the agents' history too,
  // as the spend does.
  const count = rows.length + past.length;
  // The project's name ends its path; the folder it sits in is the rest.
  const folder = project.path.slice(0, Math.max(project.path.search(/[\\/][^\\/]*$/), 0));
  const facts: { label: string; value: React.ReactNode }[] = [
    {
      label: t("project.folder"),
      value: (
        <span className="truncate" title={masked ? undefined : project.path}>
          <MaskedText value={folder || project.path} />
        </span>
      ),
    },
  ];
  if (branch)
    facts.push({
      label: t("project.branch"),
      value: (
        <span className="flex items-center gap-1">
          <HugeiconsIcon icon={GitBranchIcon} strokeWidth={2} className="size-3.5" />
          <MaskedText value={branch} />
        </span>
      ),
    });
  if (machine) facts.push({ label: t("project.machine"), value: <NodeName node={machine} /> });
  if (spent)
    facts.push({
      label: t("project.spentLabel"),
      value: (
        <span
          className="tabular-nums"
          title={`${t("projects.tokens", { n: compact(tokens(spent)) })}\n${t("usage.estimate")}`}
        >
          {money(spent.cost)}
        </span>
      ),
    });
  if (synced)
    facts.push({
      label: t("project.count"),
      value: <span className="tabular-nums">{formatNumber(count)}</span>,
    });
  facts.push({ label: t("childDefaults.title"), value: startDefaults });
  return (
    <AgentAppPage
      data-slot="project-overview"
      title={
        <MaskedFolder name={projectNames([project]).get(project.id)!.name} path={project.path} />
      }
    >
      <FactList>
        {facts.map(({ label, value }) => (
          <Fact key={label} label={label}>
            {value}
          </Fact>
        ))}
      </FactList>
      <PageSearch
        text={text}
        onText={setText}
        titles={shownRows.length + shownPast.length + background.length}
        client={client}
        project={project.path}
        sessions={sessions}
        history={past}
        commands={commands}
        {...(node ? { node } : {})}
      >
        {project.unavailable !== undefined && (
          <Alert className="min-w-0">
            <AlertTitle>{t("chats.unavailable")}</AlertTitle>
            <AlertDescription className="min-w-0 wrap-anywhere">
              {privateText(project.unavailable, masked)}
            </AlertDescription>
          </Alert>
        )}
        {pressing.length > 0 && (
          <AgentAppProjectSection title={t("project.attention")}>
            <ConversationLines rows={pressing} href={href} now={now} />
          </AgentAppProjectSection>
        )}
        <RunningCommandRows rows={background} onOpen={onCommand} />
        {days.map((day) => (
          <AgentAppProjectSection key={day.title} title={day.title}>
            <ConversationLines rows={day.rows} href={href} now={now} />
          </AgentAppProjectSection>
        ))}
        {synced && rows.length === 0 && past.length === 0 && (
          <EmptyNote label={t("project.empty")} />
        )}
        {shownPast.length > 0 && (
          <PastSessions
            {...(node ? { node } : {})}
            past={shownPast}
            agents={agents}
            commands={commands}
            usage={usage}
          />
        )}
      </PageSearch>
    </AgentAppPage>
  );
}
