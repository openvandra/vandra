import {
  CpuIcon,
  Folder01Icon,
  GitBranchIcon,
  MoreHorizontalIcon,
  PlusSignIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { PROCESSES } from "@vandra/app";
import { type ReactNode, useMemo, useState } from "react";
import { AgentAppPage, AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { ConversationStatusMark, pressing } from "@/components/agent-app/conversation-status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemLink,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useCollection } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { outOfReach } from "../node/outOfReach.ts";
import { formatNumber } from "../shared/format.ts";
import { Masked, MaskedFolder, MaskedText, MaskedTitle, useMasking } from "../shared/Masked.tsx";
import { copyPrivateText, privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { PairAgain } from "../shared/PairAgain.tsx";
import { heaviestFirst, memoryText, processBytes } from "./agentProcess.ts";
import { NodeConnectionMark, NodePathLabel } from "./ConnectionMark.tsx";
import {
  ConversationLines,
  type ConversationRow,
  conversationDays,
  conversationRows,
} from "./ConversationRows.tsx";
import { byTitle } from "./latestSearch.ts";
import type { NodeModel } from "./nodeModels.ts";
import { PageSearch } from "./PageSearch.tsx";
import { PastSessions, relative } from "./PastSessions.tsx";
import {
  inLists,
  pastAtHome,
  pastWithoutDirectory,
  projectDir,
  sessionHeading,
  sessionTitle,
  unlistedOf,
  withArchived,
} from "./projects.ts";
import { type ProjectRow, projectsList, visibleProjects } from "./projectsList.ts";
import { ResourceSummary } from "./ResourceSummary.tsx";
import { RunningCommandRows } from "./RunningCommandRows.tsx";
import { type RunningCommand, runningCommands } from "./runningCommands.ts";
import { ScratchPlace } from "./ScratchPlace.tsx";
import { SessionProcessItem } from "./SessionProcessItem.tsx";
import { useSteadyOrder } from "./steadyOrder.ts";
import { money } from "./usage.ts";
import { useBranches } from "./useBranches.ts";

// foundFirst is how many folders from the agents' history show at first.
const foundFirst = 5;
// projectColumns are a project row's after its name: branch, cost, when
// it was last active, then its status and menu. Where the list is narrow
// (the sidebar open beside it), the cost and then the branch give way, so
// that the name keeps its room.
const projectColumns = 4;

// MachinePage is one machine, chosen first among them: how it is reached,
// its projects, and the conversations in none, over the composer that
// starts one there.
export function MachinePage({
  network,
  nodes,
  models,
  nodeKey,
  node: routeNode,
  onCommand,
  href,
  projectMenu,
  onPick,
  onAddProject,
}: {
  network: Uint8Array;
  nodes: NodeClient[];
  models: Map<string, NodeModel>;
  nodeKey: string;
  // node is the route's, where it is not the entry Node.
  node?: string;
  onCommand: (command: RunningCommand) => void;
  href: (target: { project: string } | { conversation: string }) => string;
  projectMenu: (project: { id: string; path: string }) => ReactNode;
  onPick: (node: string) => void;
  onAddProject: () => void;
}) {
  const [now] = useState(() => Date.now());
  const masked = useMasking();
  const [allFound, setAllFound] = useState(false);
  const [text, setText] = useState("");
  const hours = useMemo(
    () => new Map([...models].map(([key, model]) => [key, model.hours])),
    [models],
  );
  const rows = useMemo(
    () => projectsList(nodes, models, hours, network),
    [nodes, models, hours, network],
  );
  const node = nodes.find(({ entry }) => entry.key === nodeKey) ?? nodes[0]!;
  const model = models.get(node.entry.key);
  const online = node.entry.state === "connected";
  const mine = rows.filter((r) => r.node.key === node.entry.key);
  const listed = visibleProjects(
    mine.filter((r) => r.listed),
    "",
    node.entry.key,
    "recent",
  );
  // The folders the agents worked in that are no project yet, to add.
  const unlisted = visibleProjects(
    mine.filter((r) => !r.listed),
    "",
    node.entry.key,
    "recent",
  );
  const shownUnlisted = allFound ? unlisted : unlisted.slice(0, foundFirst);
  const branches = useBranches(
    online ? node.client : undefined,
    [...listed, ...shownUnlisted].map((r) => r.path),
  );
  // What is shown of the projects while a search is typed: every folder
  // that matches.
  const searching = text.trim() !== "";
  // Neither moves as the agents work, but as the reader searches, shows
  // every folder or turns to another machine, so that a row is not swapped
  // for another as they reach for its menu.
  const steady = `${node.entry.key}\n${text}\n${allFound}`;
  const foundListed = useSteadyOrder(
    visibleProjects(listed, text, node.entry.key, "recent"),
    (r) => r.id,
    steady,
  );
  const foundUnlisted = useSteadyOrder(
    searching ? visibleProjects(unlisted, text, node.entry.key, "recent") : shownUnlisted,
    (r) => r.id,
    steady,
  );
  // Every conversation on the machine, where each is named by its project.
  const conversations = conversationRows(
    (model?.sessions ?? []).filter(inLists),
    model?.requests ?? [],
    model?.usage ?? new Map(),
  );
  const pressingRows = conversations.filter((r) => r.status);
  const placeOf = (row: ConversationRow) =>
    row.session.scratch || row.session.home
      ? t("draft.none")
      : (mine.find((p) => p.path === projectDir(row.session))?.name ?? projectDir(row.session));
  // The machine's conversations in no project: in a directory the Node
  // made for one, or the home directory.
  const loose = conversations.filter((r) => !r.status && (r.session.scratch || r.session.home));
  const rowTitle = (r: ConversationRow) => sessionTitle(r.session);
  const foundPressing = byTitle(pressingRows, text, rowTitle);
  const foundLoose = byTitle(loose, text, rowTitle);
  const conversationHref = (session: string) =>
    href({ conversation: `${node.entry.key}:${session}` });
  const homePast = useMemo(
    () =>
      pastAtHome(
        withArchived(model?.history ?? [], model?.sessions ?? []),
        unlistedOf(model?.sessions ?? []),
      ),
    [model?.history, model?.sessions],
  );
  const foundHomePast = byTitle(homePast, text, (p) => p.title || t("session.untitled"));
  const unknownPast = pastWithoutDirectory(
    withArchived(model?.history ?? [], model?.sessions ?? []),
    unlistedOf(model?.sessions ?? []),
  );
  const foundUnknownPast = byTitle(unknownPast, text, (p) => p.title || t("session.untitled"));
  const processRows = useCollection(node.client, PROCESSES);
  // The agent processes running on the machine, the heaviest first, of
  // conversations it lists.
  const running = useMemo(() => {
    const byId = new Map((model?.sessions ?? []).map((s) => [s.id, s]));
    return heaviestFirst(processRows ?? []).flatMap((r) => {
      const session = byId.get(r.session);
      return session
        ? [
            {
              ...r,
              conversation: session,
              agent: model?.agents.find((a) => a.id === session.agent),
              ...sessionHeading(session),
            },
          ]
        : [];
    });
  }, [processRows, model?.sessions, model?.agents]);
  const background =
    online && model?.synced ? runningCommands(model.sessions, text, processRows) : [];
  const foundRunning = byTitle(running, text, (r) => r.title);
  const projectRow = (project: ProjectRow) => {
    const status = pressing
      .filter((s) => s !== "unread")
      .find((s) => project.conversations.some((c) => c.status === s));
    const branch = branches?.get(project.path);
    return (
      <Item
        key={project.id}
        role="listitem"
        size="compact"
        data-slot="machine-project"
        data-path={project.path}
      >
        <ItemMedia variant="icon" className="text-muted-foreground">
          <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
        </ItemMedia>
        <ItemContent className="min-w-0">
          <ItemTitle>
            {/* The path gives way to the name, and the name to the row. */}
            <ItemLink href={href({ project: project.id })} className="max-w-full shrink-0 truncate">
              <MaskedFolder name={project.name} path={project.path} />
              {project.hint && (
                <span className="font-normal text-muted-foreground">
                  {" "}
                  <Masked value={project.hint} />
                </span>
              )}
            </ItemLink>
            <span
              className="truncate font-normal text-muted-foreground text-xs max-sm:hidden @max-lg:hidden"
              title={masked ? undefined : project.path}
            >
              <MaskedText value={project.path} />
            </span>
          </ItemTitle>
        </ItemContent>
        <ItemMeta align="start" hideBelow="md" className="flex max-w-32 items-center gap-1">
          {branch && (
            <>
              <HugeiconsIcon icon={GitBranchIcon} strokeWidth={2} className="size-3 shrink-0" />
              <span className="truncate">
                <MaskedText value={branch} />
              </span>
            </>
          )}
        </ItemMeta>
        <ItemMeta hideBelow="lg" title={project.spent ? t("usage.estimate") : undefined}>
          {project.spent ? money(project.spent.cost) : ""}
        </ItemMeta>
        <ItemMeta>{project.active > 0 ? relative(project.active, now) : ""}</ItemMeta>
        {/* Kept where it is empty, so that the row fills the group's columns. */}
        <ItemActions>
          {status && <ConversationStatusMark status={status} label={t(`projects.${status}`)} />}
          {project.listed && (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    className="relative touch-target"
                    aria-label={t("projects.menu", { name: privateText(project.name, masked) })}
                  />
                }
              >
                <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" sheetTitle={masked ? "***" : project.name}>
                <DropdownMenuItem onClick={() => void copyPrivateText(project.path)}>
                  <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
                  {t("projects.copy")}
                </DropdownMenuItem>
                {projectMenu(project)}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </ItemActions>
      </Item>
    );
  };
  const lists = (
    <>
      {foundPressing.length > 0 && (
        <AgentAppProjectSection title={t("project.attention")}>
          <ConversationLines
            rows={foundPressing}
            href={conversationHref}
            now={now}
            place={placeOf}
          />
        </AgentAppProjectSection>
      )}
      <RunningCommandRows rows={background} onOpen={onCommand} />
      {(!searching || foundListed.length > 0) && (
        <AgentAppProjectSection
          title={t("projects.title")}
          action={
            <Button
              variant="ghost"
              size="xs"
              className="text-muted-foreground"
              onClick={onAddProject}
            >
              <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} data-icon="inline-start" />
              {t("project.add")}
            </Button>
          }
        >
          {foundListed.length > 0 ? (
            <ProjectRows>{foundListed.map(projectRow)}</ProjectRows>
          ) : model?.synced ? (
            <p className="text-muted-foreground text-sm">
              {unlisted.length > 0 ? t("machine.noProjects") : t("projects.noneHint")}
            </p>
          ) : null}
        </AgentAppProjectSection>
      )}
      {
        <>
          {model?.synced && foundUnlisted.length > 0 && (
            <AgentAppProjectSection
              title={t("machine.unlisted")}
              action={
                !searching &&
                unlisted.length > foundFirst && (
                  <Button
                    variant="ghost"
                    size="xs"
                    className="text-muted-foreground"
                    onClick={() => setAllFound(!allFound)}
                  >
                    {allFound
                      ? t("machine.fewer")
                      : t("machine.all", { n: formatNumber(unlisted.length) })}
                  </Button>
                )
              }
            >
              <ProjectRows>{foundUnlisted.map(projectRow)}</ProjectRows>
            </AgentAppProjectSection>
          )}
          {foundLoose.length > 0 && (
            <AgentAppProjectSection
              id={noProjectSection}
              title={t("machine.loose")}
              action={
                model && online ? (
                  <ScratchPlace client={node.client} commands={model.commands} />
                ) : undefined
              }
            >
              {conversationDays(foundLoose, now).map((day) => (
                <div key={day.title} className="flex flex-col gap-1">
                  <h3 className="text-muted-foreground text-xs">{day.title}</h3>
                  <ConversationLines rows={day.rows} href={conversationHref} now={now} />
                </div>
              ))}
            </AgentAppProjectSection>
          )}
          {model && foundHomePast.length > 0 && (
            <PastSessions
              past={foundHomePast}
              agents={model.agents}
              {...(routeNode ? { node: routeNode } : {})}
              commands={model.commands}
              usage={model.usage}
              title={t("past.homeTitle")}
              {...(foundLoose.length > 0 ? {} : { id: noProjectSection })}
            />
          )}
          {model && foundUnknownPast.length > 0 && (
            <PastSessions
              past={foundUnknownPast}
              agents={model.agents}
              {...(routeNode ? { node: routeNode } : {})}
              commands={model.commands}
              usage={model.usage}
              title={t("past.unknownDirectory")}
            />
          )}
          {online && foundRunning.length > 0 && (
            <AgentAppProjectSection title={t("machine.processes")}>
              <ItemGroup columns={3}>
                {foundRunning.map((r) => (
                  <Item key={r.session} role="listitem" size="compact">
                    <ItemMedia variant="icon" className="text-muted-foreground">
                      <HugeiconsIcon icon={CpuIcon} strokeWidth={2} />
                    </ItemMedia>
                    <ItemContent className="min-w-0">
                      <ItemTitle>
                        <ItemLink href={conversationHref(r.session)} className="truncate">
                          <MaskedTitle {...r} />
                        </ItemLink>
                      </ItemTitle>
                      <ItemDescription>
                        {t("resources.count", { count: formatNumber(r.process.processes) })}
                      </ItemDescription>
                    </ItemContent>
                    <ItemMeta>
                      {r.process.footprintBytes === undefined
                        ? t("resources.rss")
                        : t("resources.footprint")}{" "}
                      · {memoryText(processBytes(r.process))}
                    </ItemMeta>
                    <ItemMeta hideBelow="md">{relative(Number(r.process.startedMs), now)}</ItemMeta>
                    <ItemActions>
                      {model && r.agent?.stops && (
                        <DropdownMenu>
                          <DropdownMenuTrigger
                            render={
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="relative touch-target"
                                aria-label={t("chats.menu", {
                                  conversation: privateText(r.title, masked),
                                })}
                              />
                            }
                          >
                            <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
                          </DropdownMenuTrigger>
                          <DropdownMenuContent
                            align="end"
                            sheetTitle={privateText(r.title, masked)}
                          >
                            <SessionProcessItem
                              client={node.client}
                              commands={model.commands}
                              session={r.conversation}
                              agent={r.agent}
                            />
                          </DropdownMenuContent>
                        </DropdownMenu>
                      )}
                    </ItemActions>
                  </Item>
                ))}
              </ItemGroup>
            </AgentAppProjectSection>
          )}
        </>
      }
    </>
  );
  return (
    <AgentAppPage
      data-slot="machine-page"
      {...(nodes.length > 1
        ? {
            tabs: (
              <Tabs value={node.entry.key} onValueChange={(value) => onPick(String(value))}>
                <TabsList
                  variant="line"
                  rule
                  aria-label={t("projects.node")}
                  className="overflow-x-auto"
                >
                  {nodes.map(({ entry }, index) => {
                    const off = entry.state !== "connected";
                    const count = rows.filter((r) => r.node.key === entry.key && r.listed).length;
                    return (
                      <TabsTrigger key={entry.key} value={entry.key}>
                        <NodeIcon os={entry.os} />
                        {masked ? `*** #${index + 1}` : entry.name}
                        {off ? (
                          <Badge variant="outline">{t("devices.offline")}</Badge>
                        ) : (
                          <Badge variant="secondary">{formatNumber(count)}</Badge>
                        )}
                      </TabsTrigger>
                    );
                  })}
                </TabsList>
              </Tabs>
            ),
          }
        : {})}
      title={
        <span className="inline-flex max-w-full items-center gap-2">
          <NodeIcon os={node.entry.os} />
          <span className="truncate">
            <Masked value={node.entry.name} />
          </span>
        </span>
      }
      actions={
        // On the title's line: how the Node is reached.
        <span className="flex h-7 items-center gap-2 text-muted-foreground text-sm">
          <NodeConnectionMark node={node} />
          <NodePathLabel node={node} icon />
        </span>
      }
      {...(online
        ? {}
        : {
            description: (
              <span className="inline-flex flex-wrap items-center gap-2 ps-8">
                {t("draft.machineOffline")}
                {outOfReach(nodes.map((n) => n.entry)) && <PairAgain />}
              </span>
            ),
          })}
    >
      {online && <ResourceSummary client={node.client} />}
      {model ? (
        <PageSearch
          text={text}
          onText={setText}
          titles={
            foundPressing.length +
            foundListed.length +
            foundUnlisted.length +
            foundLoose.length +
            foundHomePast.length +
            foundUnknownPast.length +
            background.length +
            foundRunning.length
          }
          client={node.client}
          sessions={model.sessions}
          history={model.history}
          commands={model.commands}
          {...(routeNode ? { node: routeNode } : {})}
        >
          {lists}
        </PageSearch>
      ) : (
        lists
      )}
    </AgentAppPage>
  );
}

// ProjectRows are the project rows of a list, in as many columns as its
// width leaves the names room for.
function ProjectRows({ children }: { children: ReactNode }) {
  return <ItemGroup columns={projectColumns}>{children}</ItemGroup>;
}

// noProjectSection is where the machine page lists the conversations in
// no project; only the first such section takes it.
const noProjectSection = "no-project";

// showNoProject scrolls to it once it is on the page, which a click on a
// link to the page may still be rendering.
export function showNoProject(frames = 20): void {
  const section = document.getElementById(noProjectSection);
  if (section) section.scrollIntoView({ block: "start" });
  else if (frames > 0) requestAnimationFrame(() => showNoProject(frames - 1));
}
