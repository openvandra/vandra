import { create } from "@bufbuild/protobuf";
import { Archive02Icon, PencilEdit02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  type Agent,
  decodeArchiveResult,
  decodeSession,
  mergePairings,
  ReachSchema,
  SESSIONS,
  type Session,
  SessionState,
  scopedId,
  usageId,
} from "@vandra/app";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useEffectEvent,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  AgentApp,
  AgentAppHeader,
  type AgentAppLabels,
  type AgentAppPanelTriggerState,
  agentAppTitlebarControls,
} from "@/components/agent-app/agent-app";
import type { AgentAppSidebarLabels, AppTarget } from "@/components/agent-app/agent-app-sidebar";
import { ProjectLabelContext } from "@/components/agent-app/project-picker";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { Empty, EmptyDescription, EmptyHeader } from "@/components/ui/empty";
import { Spinner } from "@/components/ui/spinner";
import { Toaster, toast } from "@/components/ui/toast";
import { FoldProvider } from "@/hooks/use-fold";
import { useIsMobile } from "@/hooks/use-mobile";
import type { NodeClient } from "../node/nodes.ts";
import { outOfReach } from "../node/outOfReach.ts";
import { linkLoss } from "../node/retries.ts";
import { ConnectionGate } from "../shared/BrandWait.tsx";
import { useBackForward } from "../shared/backForward.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { Masked, MaskedTitle, useMasking } from "../shared/Masked.tsx";
import { maskFolder, maskText, placeholder, privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PairAgain } from "../shared/PairAgain.tsx";
import { SidebarEdge } from "../shared/SidebarEdge.tsx";
import { desktopWindow, firstLaunch, moveWindowByTitlebar } from "../shared/shell.ts";
import { useBarEdge } from "../shared/shellBar.ts";
import { useMessageLocale } from "../shared/useMessages.ts";
import { AddMachinePage } from "./AddMachinePage.tsx";
import { AllMachinesPage } from "./AllMachinesPage.tsx";
import { ArchiveDialog } from "./ArchiveDialog.tsx";
import { AreaSidebar } from "./AreaSidebar.tsx";
import { archiveDescendants, observeStopped, stopAndArchive } from "./archive.ts";
import { areaOf } from "./area.ts";
import { projectPage } from "./barProjects.ts";
import { NodeConnectionMark } from "./ConnectionMark.tsx";
import { ComposerFocusCovered } from "./composerFocus.ts";
import { conversationShortcuts } from "./conversationShortcuts.ts";
import { mentionConversations } from "./conversationSuggestions.ts";
import { DevicesStep } from "./DevicesStep.tsx";
import { FaviconsContext } from "./favicons.tsx";
import { met, rememberMet } from "./firstLook.ts";
import type { GuestConnections } from "./guestConnection.ts";
import { HttpsPage } from "./HttpsPage.tsx";
import { ImagesContext } from "./images.tsx";
import { LanPage } from "./LanPage.tsx";
import { LocalPathShowing } from "./LocalPathLink.tsx";
import { MachinePage, showNoProject } from "./MachinePage.tsx";
import { MentionConversations } from "./MentionSuggestions.tsx";
import { MessageParties } from "./MessageParties.tsx";
import { NetworkName } from "./NetworkName.tsx";
import { NetworkPage } from "./NetworkPage.tsx";
import { NewConversation } from "./NewConversation.tsx";
import { NodeNotices } from "./NodeNotices.tsx";
import { NodesPage } from "./NodesPage.tsx";
import { emptyNodeModel, type NodeModel, useNodeModels } from "./nodeModels.ts";
import { entryNode, preferredNode, rememberNode } from "./nodePreference.ts";
import { nodeProjects } from "./nodeProjects.tsx";
import { OpenLink } from "./OpenLink.tsx";
import { OpenProjectItem } from "./OpenProjectItem.tsx";
import { PairingApproval } from "./PairingApproval.tsx";
import { PairPage } from "./PairPage.tsx";
import { ProjectDialog } from "./ProjectDialog.tsx";
import { ProjectView } from "./ProjectView.tsx";
import { ProvidersPage } from "./ProvidersPage.tsx";
import { networkLimits } from "./planLimits.ts";
import { PreviewPanels } from "./preview.tsx";
import { machineHints } from "./projectHints.ts";
import { rememberProject } from "./projectPreference.ts";
import {
  archivable,
  fewerChildren,
  pastAtHome,
  projectDir,
  projectsOf,
  sessionHeading,
  sessionRunning,
  unlistedOf,
  waitingSessions,
  withArchived,
} from "./projects.ts";
import { projectsList } from "./projectsList.ts";
import { networkProviders } from "./providerHome.ts";
import type { OwnNode } from "./providerPlaces.ts";
import { everyAgent, providersFor } from "./providers.ts";
import { RelayPage } from "./RelayPage.tsx";
import { RenameDialog } from "./RenameDialog.tsx";
import { readRailLabels, rememberRailLabels } from "./railLabels.ts";
import { navigate, type Route, resolveNode, routeHref, useRoute } from "./route.ts";
import type { RunningCommand } from "./runningCommands.ts";
import { SearchDialog } from "./SearchDialog.tsx";
import { SearchPage } from "./SearchPage.tsx";
import { type SessionAction, SessionMenuItems } from "./SessionMenuItems.tsx";
import { SessionProcessItem } from "./SessionProcessItem.tsx";
import { SessionSidebar } from "./SessionSidebar.tsx";
import { SettingsPage } from "./SettingsPage.tsx";
import { SharingPage } from "./SharingPage.tsx";
import { ShellBar } from "./ShellBar.tsx";
import { FilesContext } from "./ShownFiles.tsx";
import { subagentOfRow, subagentRowId } from "./subagents.ts";
import { UnarchiveButton } from "./UnarchiveButton.tsx";
import { BridgeNodes } from "./useBridging.ts";
import { useMinute, useOwnPermanent, useOwnTemporary } from "./useOwnTemporary.ts";
import { useProjectActions } from "./useProjectActions.tsx";
import { useSharedCatalog } from "./useSharedRows.ts";
import { WorkspaceRail } from "./WorkspaceRail.tsx";

// Share warming and route rendering's imports, including both usage views.
function once<T>(load: () => Promise<T>): () => Promise<T> {
  let pending: Promise<T> | undefined;
  return () =>
    (pending ??= load().catch((error: unknown) => {
      pending = undefined;
      throw error;
    }));
}

const guestModule = once(() => import("./GuestConversation.tsx"));
const terminalModule = once(() => import("./NativeTerminal.tsx"));
const sessionModule = once(() => import("./SessionView.tsx"));
const subagentModule = once(() => import("./SubagentView.tsx"));
const usageModule = once(() => import("./UsagePage.tsx"));
const quotaModule = once(() => import("./QuotaPage.tsx"));
const workspaceModules = [
  guestModule,
  terminalModule,
  sessionModule,
  subagentModule,
  usageModule,
  quotaModule,
];

const GuestConversation = lazy(() =>
  guestModule().then(({ GuestConversation }) => ({ default: GuestConversation })),
);
const NativeTerminal = lazy(terminalModule);
const SessionView = lazy(() =>
  sessionModule().then(({ SessionView }) => ({ default: SessionView })),
);
const SubagentView = lazy(() =>
  subagentModule().then(({ SubagentView }) => ({ default: SubagentView })),
);
const UsagePage = lazy(() => usageModule().then(({ UsagePage }) => ({ default: UsagePage })));
const AllUsagePage = lazy(() =>
  usageModule().then(({ AllUsagePage }) => ({ default: AllUsagePage })),
);
const QuotaPage = lazy(() => quotaModule().then(({ QuotaPage }) => ({ default: QuotaPage })));

// barSidebarWidth is the sidebar's width beside the iOS app's vertical bar
// (the iPhone Duo open): the system's own sidebar column there, as its
// apps (Settings, Files, Reminders) draw it, its end well short of the
// hinge.
const barSidebarWidth = 320;
// barMainWidth is the main area's narrowest that width gives way to: a
// touch screen's, as the system's own detail column there is narrower
// than a desktop's. A panel and the sidebar's folding keep theirs.
const barMainWidth = 432;

const privateLabels = { name: maskFolder, path: maskText, hint: () => placeholder };

export function Workspace({
  nodes,
  guests,
  entryKey,
  ownKey,
  networkName,
  network,
}: {
  nodes: NodeClient[];
  guests: GuestConnections;
  entryKey: string;
  ownKey: string;
  networkName: string | undefined;
  network: Uint8Array;
}) {
  useEffect(() => {
    // Yield the first paint, then fetch routes while the page origin is
    // reachable: a relay carries the protocol, not HTTP module requests.
    const warm = setTimeout(() => {
      for (const load of workspaceModules) void load().catch(() => {});
    }, 100);
    return () => clearTimeout(warm);
  }, []);
  const masked = useMasking();
  const route = useRoute();
  const models = useNodeModels(nodes, ownKey);
  const bridgeNodes = useMemo(() => ({ nodes, models, network }), [nodes, models, network]);
  const shared = useSharedCatalog(nodes, guests);
  const entry = entryNode(nodes, entryKey)!;
  const phone = useIsMobile();
  // The iOS app's vertical bar, where the phone has one, has the rail's
  // areas, back and forward and the side panel's button.
  const shellBar = useBarEdge() !== null;
  const [panelTrigger, setPanelTrigger] = useState<AgentAppPanelTriggerState | null>(null);
  const backForward = useBackForward();
  useEffect(() => moveWindowByTitlebar(agentAppTitlebarControls), []);
  const key =
    (route.kind === "home" || route.kind === "new") && !route.node
      ? preferredNode(
          nodes.map((n) => n.entry.key),
          entryKey,
        )
      : resolveNode(
          route.node,
          nodes.map((n) => n.entry.key),
          entryKey,
        );
  const selected = nodes.find((n) => n.entry.key === key) ?? entry;
  useEffect(() => {
    if (key && selected.entry.key && ["conversation", "project", "new"].includes(route.kind))
      rememberNode(selected.entry.key);
  }, [key, selected.entry.key, route.kind]);
  const routeNode = selected.entry.key === entryKey ? {} : { node: selected.entry.key };
  const [railLabels, setRailLabels] = useState(readRailLabels);
  // searching is the search dialog open, from the sidebar or command-K.
  const [searching, setSearching] = useState(false);
  const empty = useMemo(() => emptyNodeModel(selected.client), [selected.client]);
  const model = models.get(selected.entry.key) ?? empty;
  const {
    client,
    commands,
    images,
    files,
    favicons,
    sessions,
    requests,
    history,
    usage,
    agents,
    providers,
  } = model;
  // An account's plan as every machine saw it, the latest of each window.
  const limits = useMemo(
    () =>
      networkLimits(
        model.limits,
        [...models].flatMap(([key, m]) => (key === selected.entry.key ? [] : [m.limits])),
      ),
    [model.limits, models, selected.entry.key],
  );
  const connection = selected.entry.state;
  const locale = useMessageLocale();
  // biome-ignore lint/correctness/useExhaustiveDependencies: Conversation fallbacks are catalog text.
  const views = useMemo(
    () => nodeProjects(nodes, models, { network, here: entryKey, masked }),
    [nodes, models, network, entryKey, locale, masked],
  );
  const mentionable = useMemo(
    () =>
      mentionConversations(
        network,
        nodes.map((n) => n.entry),
        views.sessions,
        views.projects,
      ),
    [network, nodes, views],
  );
  const shownId =
    route.kind === "conversation"
      ? route.subagent === undefined
        ? scopedId(selected.entry.key, route.id)
        : subagentRowId(scopedId(selected.entry.key, route.id), route.subagent)
      : undefined;
  const sidebarProjects = useMemo(() => {
    // The sidebar lists every machine's projects together: remote projects
    // name their machine, and one name on two machines is told apart by it.
    const byKey = new Map(nodes.map(({ entry }) => [entry.key, entry]));
    const hints = machineHints(
      views.projects.flatMap((p) => {
        const node = byKey.get(p.id.slice(0, 64));
        return node ? [{ id: p.id, path: p.path, node }] : [];
      }),
      nodes.length > 1 ? entryKey : undefined,
    );
    return views.projects.map((p) => {
      const hint = hints.get(p.id);
      return {
        ...p,
        ...(hint ? { hint } : {}),
        conversations: fewerChildren(p.conversations, shownId),
      };
    });
  }, [nodes, views.projects, shownId, entryKey]);
  const sidebarLoose = useMemo(() => fewerChildren(views.loose, shownId), [views.loose, shownId]);
  // Usage is not shown on a new conversation, so no hours are needed.
  // biome-ignore lint/correctness/useExhaustiveDependencies: Project conversations include translated fallbacks.
  const draftRows = useMemo(
    () => projectsList(nodes, models, new Map(), network),
    [nodes, models, network, locale],
  );
  const [draftKey, setDraftKey] = useState(0);
  // Bumped when the devices step ends, to show the machine page.
  const [, setMetCount] = useState(0);
  // adding is the Node a project is being added on.
  const [adding, setAdding] = useState<string | null>(null);
  const { error, addAndOpen, add, projectMenu } = useProjectActions(
    models,
    selected.entry.key,
    entryKey,
  );
  const sidebarRoute = (target: AppTarget): Route => {
    if ("noProject" in target) return { kind: "new" };
    const value = "conversation" in target ? target.conversation : target.project;
    const node = value.slice(0, 64);
    const id = value.slice(65);
    const sub = "conversation" in target ? subagentOfRow(id) : undefined;
    return {
      ...(sub
        ? { kind: "conversation" as const, id: sub.conversation, subagent: sub.call }
        : "conversation" in target
          ? { kind: "conversation" as const, id }
          : { kind: "project" as const, path: id }),
      ...(node === entryKey ? {} : { node }),
    };
  };
  const sidebarHref = (target: AppTarget) => routeHref(sidebarRoute(target));
  const pairings = mergePairings(
    nodes.flatMap(({ entry }) => {
      const model = models.get(entry.key);
      return model ? [{ node: entry, rows: model.pairings }] : [];
    }),
    Date.now(),
  );
  const [renaming, setRenaming] = useState<string>();
  const archiveLifetime = useRef(new AbortController());
  useEffect(() => {
    const lifetime = new AbortController();
    archiveLifetime.current = lifetime;
    return () => lifetime.abort();
  }, []);
  type ArchiveReview = { id: string; running: boolean; descendants: Session[] };
  const [archiving, setArchiving] = useState<ArchiveReview>();
  const archiveBusy = useRef(new Set<string>());
  const archive = async (id: string, confirmed?: ArchiveReview) => {
    const source = views.sessions.find((s) => s.id === id);
    if (!source || archiveBusy.current.has(id)) return;
    const running = sessionRunning(source.row);
    const descendants =
      confirmed?.descendants ?? archiveDescendants(id, views.parents, views.sessions);
    if ((!confirmed && descendants.length) || (running && !confirmed?.running)) {
      setArchiving({ id, running, descendants });
      return;
    }
    const model = models.get(source.node.key)!;
    const reviewed = descendants.map((row) => row.id);
    const submit = (cancelOnly: boolean) =>
      reviewed.length
        ? model.commands.archiveReviewed(source.row.id, reviewed, cancelOnly)
        : model.commands.archiveLeaf(source.row.id, cancelOnly);
    archiveBusy.current.add(id);
    try {
      const out = await stopAndArchive(
        {
          cancelForArchive: () => submit(true),
          archive: () => submit(false),
        },
        running
          ? () =>
              observeStopped(
                model.client,
                SESSIONS,
                source.row.id,
                (data) => {
                  const row = decodeSession(data);
                  return row.state === SessionState.IDLE && !sessionRunning(row);
                },
                archiveLifetime.current.signal,
              )
          : undefined,
        archiveLifetime.current.signal,
      );
      if (!out.accepted) {
        toast.add({ title: privateText(out.message) });
        return;
      }
      if (out.result) {
        const { kept } = decodeArchiveResult(out.result);
        if (kept.length) {
          toast.add({
            title: t("session.archiveKept", { n: kept.length }),
            description: privateText([...new Set(kept.map((child) => child.reason))].join(" ")),
          });
        }
      }
      if (location.hash === sidebarHref({ conversation: id })) navigate({ kind: "home" });
    } catch {
      toast.add({ title: t("guest.unreachable") });
    } finally {
      archiveBusy.current.delete(id);
    }
  };
  // renameArchive is the end of a conversation's menu, in the sidebar and
  // its header alike.
  const renameArchive = (id: string) => {
    const source = views.sessions.find((s) => s.id === id);
    const model = source && models.get(source.node.key);
    return (
      <>
        {source && model && (
          <SessionProcessItem
            client={model.client}
            commands={model.commands}
            session={source.row}
            agent={model.agents.find((a) => a.id === source.row.agent)}
          />
        )}
        <DropdownMenuItem onClick={() => setRenaming(id)}>
          <HugeiconsIcon icon={PencilEdit02Icon} strokeWidth={2} />
          {t("session.rename")}
        </DropdownMenuItem>
        <DropdownMenuItem disabled={!archivable(source?.row)} onClick={() => void archive(id)}>
          <HugeiconsIcon icon={Archive02Icon} strokeWidth={2} />
          {t("session.archive")}
        </DropdownMenuItem>
      </>
    );
  };
  // The conversation takes a menu or background command action once its page shows.
  const [opening, setOpening] = useState<{ id: string; action: SessionAction | RunningCommand }>();
  const openCommand = (action: RunningCommand) => {
    const id = scopedId(selected.entry.key, action.session);
    setOpening({ id, action });
    navigate(sidebarRoute({ conversation: id }));
  };
  const onOpened = useCallback(() => setOpening(undefined), []);
  const conversationMenu = (c: { id: string }) => {
    // A subagent is its conversation's: nothing to do with it on its own.
    if (subagentOfRow(c.id)) return null;
    const source = views.sessions.find((s) => s.id === c.id);
    if (!source || source.row.nativeTerminal) return renameArchive(c.id);
    const model = models.get(source.node.key);
    if (!model) return renameArchive(c.id);
    const compact = async () => {
      try {
        const out = await model.commands.compact(source.row.id);
        if (!out.accepted) toast.add({ title: privateText(out.message) });
      } catch {
        toast.add({ title: t("guest.unreachable") });
      }
    };
    const open = (action: SessionAction) => () => {
      setOpening({ id: c.id, action });
      navigate(sidebarRoute({ conversation: c.id }));
    };
    return (
      <SessionMenuItems
        session={source.row}
        agent={model.agents.find((a) => a.id === source.row.agent)}
        onCompact={() => void compact()}
        {...(nodes.length > 1 ? { node: source.node } : {})}
        onAction={{
          ...(!temporary && { handoff: open("handoff") }),
          share: open("share"),
          changes: open("changes"),
        }}
        more={renameArchive(c.id)}
      />
    );
  };
  // Adding a project starts from the list of known projects, with the
  // Node's folders a step away.
  const addingOn = adding ?? selected.entry.key;
  const startAdding = (node?: string) =>
    setAdding(node && models.has(node) ? node : selected.entry.key);
  const waiting = useMemo(() => waitingSessions(requests), [requests]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: Project rows include translated conversation titles.
  const projects = useMemo(
    () => projectsOf(sessions, waiting, model.projects, history),
    [sessions, waiting, model.projects, history, locale],
  );
  const draftProject = route.kind === "new" ? (route.project ?? null) : null;
  // What a new conversation needs but its project, here or on a project's page.
  const temporary = useOwnTemporary(client, ownKey, useMinute());
  const permanent = useOwnPermanent(client, ownKey);
  // started is the conversation just started here, until its row arrives:
  // the Node's answer can come before its mirror shows it.
  const [started, setStarted] = useState<string>();
  const draft = {
    terminals: temporary ? [] : agents.filter((a) => a.terminal && !a.ownOff),
    ...routeNode,
    nodeKey: selected.entry.key,
    nodes: nodes.map((n) => n.entry),
    rows: draftRows,
    onPlacePick: (key: string, path: string | null) => {
      rememberNode(key);
      // None is remembered only when chosen here, not by changing machine.
      if (path || key === selected.entry.key) rememberProject(key, path ?? "");
      const there = key === entryKey ? {} : { node: key };
      // A project is started in from its page; none, from its machine's.
      navigate(path ? { kind: "project", path, ...there } : { kind: "new", ...there });
    },
    onStarted: (path: string | null, id: string) => {
      setStarted(scopedId(selected.entry.key, id));
      rememberNode(selected.entry.key);
      if (!path) return;
      rememberProject(selected.entry.key, path);
      // A folder becomes a project once a conversation starts in it.
      if (!model.projects.some((p) => p.path === path && !p.hidden))
        void add(selected.entry.key, path);
    },
    onOpenPath: (path: string) => addAndOpen(path, selected.entry.key, "new"),
    client,
    commands,
    agents: agents.filter((a) => !a.terminal),
    providers,
    limits,
    synced: model.composerSynced,
  };
  // What the agents did in the home directory is with the conversations in
  // no project, on their page.
  const homePast = useMemo(
    () => pastAtHome(withArchived(history, sessions), unlistedOf(sessions)),
    [history, sessions],
  );

  const session =
    route.kind === "conversation" ? sessions.find((s) => s.id === route.id) : undefined;
  useEffect(() => {
    if (session && shownId === started) setStarted(undefined);
  }, [session, shownId, started]);
  // A device let in for a while does not hand a conversation on.
  const project =
    route.kind === "project"
      ? projects.find((p) => p.id === route.path)
      : session?.home
        ? undefined
        : session && projects.find((p) => p.id === projectDir(session));

  const viewedProject = useRef<string | undefined>(undefined);
  useEffect(() => {
    const id = route.kind === "project" ? scopedId(selected.entry.key, route.path) : undefined;
    if (id && viewedProject.current === id && !project) navigate({ kind: "home" });
    viewedProject.current = id && project ? id : undefined;
  }, [route, selected.entry.key, project]);

  const mentions = useMemo(
    () => ({
      conversations: mentionable,
      current: session ? scopedId(selected.entry.key, session.id) : undefined,
    }),
    [mentionable, session, selected.entry.key],
  );

  const area = areaOf(route);
  // unreachable is the Node tried and not reached, rather than still being
  // reached for the first time.
  const unreachable = selected.entry.state !== "connected" && selected.entry.retries > 0;
  const machinePage = (route.kind === "new" || route.kind === "home") && draftProject === null;
  // open is what is shown whatever the Node's connection: also all the
  // Node's own pages once its mirrors hold something, as kept from before.
  const open = route.kind === "shared" || (unreachable && machinePage) || model.synced;
  const running = views.sessions.filter((s) => sessionRunning(s.row)).length;
  // The bar names the Network; its warning follows the Node being viewed,
  // which can lose its link while the entry Node stays connected.
  const sidebarHeader = (
    <span className="flex w-full min-w-0 items-center gap-2">
      <NetworkName name={networkName} client={entry.client} />
      {connection !== "connected" && <NodeConnectionMark node={selected} state={connection} />}
      {running > 0 && (
        <Badge
          variant="secondary"
          className="ms-auto tabular-nums"
          title={t("sidebar.running", { n: running })}
        >
          <span
            aria-hidden="true"
            className="size-2 shrink-0 rounded-full bg-success motion-safe:animate-pulse"
          />
          {running}
        </Badge>
      )}
    </span>
  );
  const newConversation = () => {
    setDraftKey((key) => key + 1);
    const key = preferredNode(
      nodes.map((n) => n.entry.key),
      entryKey,
    );
    navigate({ kind: "new", ...(key === entryKey ? {} : { node: key }) });
  };

  const shortcutState = useEffectEvent(() => ({
    modal:
      document.querySelector(
        '[role="dialog"], [role="alertdialog"], dialog[open], [data-phone-sheet][data-open]',
      ) !== null,
    draft: route.kind === "new" || route.kind === "home",
  }));
  const startConversation = useEffectEvent(newConversation);
  const focusComposer = useEffectEvent(() => {
    document.querySelector<HTMLElement>('[data-slot="composer"] [contenteditable="true"]')?.focus();
  });
  useEffect(
    () =>
      conversationShortcuts(window, /Mac|iP/.test(navigator.platform), {
        state: shortcutState,
        start: startConversation,
        focus: focusComposer,
      }),
    [],
  );

  let main: React.ReactNode;
  // The app opens on a new conversation, ready for a message.
  if (!key) {
    main = (
      <>
        <AgentAppHeader />
        <Empty>
          <EmptyHeader>
            <EmptyDescription>{t("sessions.missing")}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      </>
    );
  } else if (route.kind === "open") {
    main = (
      <>
        <AgentAppHeader />
        <OpenLink
          link={route.link}
          network={network}
          nodes={nodes.map((n) => ({ node: n.entry.node, key: n.entry.key }))}
        />
      </>
    );
  } else if (route.kind === "shared") {
    main = <SharedConversation id={route.id} nodes={nodes} guests={guests} catalog={shared} />;
  } else if (route.kind === "nodes" && route.add) {
    main = <AddMachinePage key={selected.entry.key} client={selected.client} />;
  } else if (route.kind === "nodes" && route.all) {
    main = <AllMachinesPage nodes={nodes} entryKey={entryKey} />;
  } else if (route.kind === "nodes") {
    main = (
      <NodesPage
        canRename={!temporary}
        key={selected.entry.key}
        node={selected}
        entry={entry.client}
        entryKey={entryKey}
        ownKey={ownKey}
      />
    );
  } else if (route.kind === "settings") {
    main = <SettingsPage nodes={nodes} models={models} entryKey={entryKey} page={route.page} />;
  } else if (route.kind === "new" || route.kind === "home") {
    main =
      draftProject === null ? (
        <NewConversation
          key={draftKey}
          {...draft}
          project={null}
          chosen="machine"
          // The machine's page names the machine itself.
          header={<AgentAppHeader />}
        >
          <MachinePage
            network={network}
            onCommand={openCommand}
            {...routeNode}
            nodes={nodes}
            models={models}
            nodeKey={selected.entry.key}
            href={sidebarHref}
            projectMenu={projectMenu}
            onPick={(key) => {
              rememberNode(key);
              navigate(key === entryKey ? { kind: "new" } : { kind: "new", node: key });
            }}
            onAddProject={() => startAdding(selected.entry.key)}
          />
        </NewConversation>
      ) : (
        <NewConversation key={draftKey} {...draft} project={draftProject} />
      );
  } else if (session?.nativeTerminal && session.unlisted) {
    main = (
      <>
        <AgentAppHeader
          title={<MaskedTitle {...sessionHeading(session)} />}
          actions={
            <UnarchiveButton
              title={sessionHeading(session).title}
              commands={commands}
              session={session.id}
            />
          }
        />
        <EmptyNote label={t("messages.status.archived")} />
      </>
    );
  } else if (session?.nativeTerminal) {
    main = (
      <Suspense fallback={<AgentAppHeader />}>
        <NativeTerminal
          key={scopedId(selected.entry.key, session.id)}
          client={client}
          session={session.id}
          title={<MaskedTitle {...sessionHeading(session)} />}
          {...(project
            ? {
                project,
                projectHref: routeHref({ kind: "project", path: project.path, ...routeNode }),
              }
            : {})}
        />
      </Suspense>
    );
  } else if (session && route.kind === "conversation" && route.subagent !== undefined) {
    main = (
      <SubagentView
        key={shownId}
        client={client}
        session={session}
        call={route.subagent}
        agent={agents.find((a) => a.id === session.agent)}
        providers={providers}
        parentHref={routeHref({ kind: "conversation", id: session.id, ...routeNode })}
        {...(project
          ? {
              project,
              projectHref: routeHref({ kind: "project", path: project.path, ...routeNode }),
            }
          : {})}
      />
    );
  } else if (session) {
    main = (
      <SessionView
        key={scopedId(selected.entry.key, session.id)}
        {...(nodes.length > 1 ? { node: selected.entry } : {})}
        {...(routeNode.node ? { routeNode: routeNode.node } : {})}
        nodeKey={selected.entry.key}
        client={client}
        link={linkLoss(selected.entry.state, selected.entry.retries)}
        unsent={model.unsent}
        {...(model.kept ? { kept: model.kept } : {})}
        machineName={selected.entry.name}
        commands={commands}
        reach={create(ReachSchema, {
          network,
          nodeKey: Uint8Array.from(selected.entry.key.match(/../g)!, (b) => Number.parseInt(b, 16)),
          endpoints: selected.entry.endpoints,
        })}
        shares={model.shares}
        reviews={model.reviews}
        session={session}
        limits={limits}
        agent={agents.find((a) => a.id === session.agent)}
        translationProviders={providers}
        providers={providersFor(
          providers,
          agents.find((a) => a.id === session.agent),
        )}
        project={project}
        requests={requests}
        prompts={model.prompts}
        usage={session.native ? usage.get(usageId(session.agent, session.native)) : undefined}
        menu={renameArchive(scopedId(selected.entry.key, session.id))}
        {...(opening?.id === scopedId(selected.entry.key, session.id) && {
          open: opening.action,
        })}
        onOpened={onOpened}
        machine={selected.entry}
        ownKey={ownKey}
      />
    );
  } else if (route.kind === "project" && project) {
    main = (
      <ProjectView
        onCommand={openCommand}
        key={`${draftKey}:${selected.entry.key}:${project.path}`}
        project={project}
        node={selected}
        model={model}
        models={models}
        machine={nodes.length > 1 ? selected.entry : undefined}
        href={(id) => sidebarHref({ conversation: scopedId(selected.entry.key, id) })}
        draft={draft}
      />
    );
  } else if (route.kind === "sharing") {
    main = (
      <SharingPage
        models={models}
        incoming={shared.rows}
        person={route.person}
        {...(route.view ? { view: route.view } : {})}
      />
    );
  } else if (route.kind === "usage" && route.quota) {
    main = (
      <QuotaPage
        nodes={nodes}
        models={models}
        href={(key, id) => sidebarHref({ conversation: scopedId(key, id) })}
      />
    );
  } else if (route.kind === "usage" && route.all) {
    main = (
      <AllUsagePage
        nodes={nodes.map((n) => ({ key: n.entry.key, name: n.entry.name, client: n.client }))}
        loose={(key) => looseDirs(models.get(key))}
      />
    );
  } else if (route.kind === "usage") {
    main = <UsagePage client={client} commands={commands} loose={looseDirs(model)} />;
  } else if (route.kind === "search") {
    main = (
      <SearchPage
        machines={[selected, ...nodes.filter((n) => n !== selected)].flatMap((n) => {
          const m = models.get(n.entry.key);
          return m && n.entry.state === "connected"
            ? [{ key: n.entry.key, name: n.entry.name, model: m }]
            : [];
        })}
        here={entryKey}
        text={route.text}
      />
    );
  } else if (route.kind === "devices") {
    // How a machine is reached is set on its page.
    const machine: Route = { kind: "nodes", ...routeNode };
    const backLabel = masked ? placeholder : selected.entry.name;
    main =
      route.page === "pair" ? (
        <PairPage key={selected.entry.key} client={selected.client} />
      ) : route.page === "https" ? (
        <HttpsPage
          key={selected.entry.key}
          client={selected.client}
          back={machine}
          backLabel={backLabel}
        />
      ) : route.page === "lan" ? (
        <LanPage
          key={selected.entry.key}
          client={selected.client}
          back={machine}
          backLabel={backLabel}
        />
      ) : (
        <NetworkPage
          key={entry.entry.key}
          nodes={nodes}
          client={entry.client}
          entryKey={entryKey}
          commands={(models.get(entry.entry.key) ?? model).commands}
          ownKey={ownKey}
          section={route.page}
        />
      );
  } else if (route.kind === "relays") {
    // The Network's, as its entry Node is connected to them.
    main = <RelayPage client={entry.client} />;
  } else if (route.kind === "providers") {
    main = (
      <ProvidersPage
        client={client}
        agents={everyAgent([...models.values()].map((m) => m.agents))}
        node={ownNodeOf(selected.entry, agents, entryKey)}
        ownNodes={nodes.map((n) =>
          ownNodeOf(n.entry, models.get(n.entry.key)?.agents ?? [], entryKey),
        )}
        machines={nodes.flatMap((n) => {
          const m = models.get(n.entry.key);
          if (!m) return [];
          return [
            {
              key: n.entry.key,
              node: n.entry.node,
              name: n.entry.name,
              ...(n.entry.os ? { os: n.entry.os } : {}),
              reachable: n.entry.state === "connected",
              holds: new Set(m.providers.map((p) => p.id)),
              locals: new Map(
                m.providers
                  .filter((p) => p.local)
                  .map((p) => [p.id, { updatedMs: p.updatedMs, keyVersion: p.keyVersion }]),
              ),
              agents: m.agents,
              client: n.client,
              commands: m.commands,
            },
          ];
        })}
        network={networkProviders(
          [...models].map(([key, m]) => [key, m.providers]),
          selected.entry.key,
        )}
        commands={commands}
        route={route}
        limits={limits}
      />
    );
  } else if (
    !model.synced ||
    (route.kind === "conversation" &&
      (shownId === started || model.unsent.some((u) => u.session === route.id)))
  ) {
    // Not known yet, rather than missing: as when just started here, or
    // its first message on its way.
    main = <AgentAppHeader />;
  } else {
    main = (
      <>
        <AgentAppHeader />
        <Empty className="min-h-0">
          <EmptyHeader>
            <EmptyDescription>{t("sessions.missing")}</EmptyDescription>
          </EmptyHeader>
        </Empty>
      </>
    );
  }

  const machines = useMemo(
    () =>
      nodes
        .filter((n) => n.entry.key !== selected.entry.key)
        .map((n) => ({ key: n.entry.key, name: n.entry.name })),
    [nodes, selected.entry.key],
  );
  // Devices asking to join are answered here, during the devices step too,
  // which invites them.
  const approval = (
    <PairingApproval
      entryKey={entryKey}
      pairings={pairings}
      commandsFor={(key) => models.get(key)!.commands}
      multi={nodes.length > 1}
    />
  );

  // The macOS app's first launch ends on its own machine with the devices
  // that can reach it; a device paired later goes straight to the workspace.
  if (
    firstLaunch.available() &&
    selected.entry.key === entryKey &&
    (route.kind === "new" || route.kind === "home") &&
    draftProject === null &&
    !met(selected.entry.key) &&
    // A Node that cannot be reached shows why, in the workspace.
    selected.entry.state !== "closed"
  )
    return (
      <>
        <DevicesStep
          client={selected.client}
          machines={machines}
          step={2}
          onDone={() => {
            rememberMet(selected.entry.key);
            setMetCount((n) => n + 1);
          }}
        />
        {approval}
      </>
    );

  return (
    <ProjectLabelContext value={masked ? privateLabels : undefined}>
      <FoldProvider>
        {!masked && <Toaster />}
        <SidebarEdge />
        <AgentApp
          railLabels={railLabels}
          // A foldable's inner screen (~700px CSS) keeps the sidebar docked
          // beside the main area rather than folding it to a sheet.
          minTouchMainWidth={368}
          sidebar={
            area === "projects" ? (
              <SessionSidebar
                onSearch={() => setSearching(true)}
                header={sidebarHeader}
                projects={sidebarProjects}
                // Each project opens to its conversations; those in no project
                // follow.
                layout="tree"
                newConversationProject="none"
                conversations={sidebarLoose}
                // Past ones alone are left to the machine page: a group of
                // only "Show all" would go to the page the reader is on.
                {...(views.loose.length > 0 && homePast.length > 0
                  ? { conversationCount: views.loose.length + homePast.length }
                  : {})}
                onSelect={(target) => {
                  if ("noProject" in target) showNoProject();
                }}
                current={
                  route.kind === "conversation" && shownId
                    ? { conversation: shownId }
                    : route.kind === "project"
                      ? { project: scopedId(selected.entry.key, route.path) }
                      : (route.kind === "new" || route.kind === "home") && draftProject === null
                        ? { noProject: true }
                        : {}
                }
                href={sidebarHref}
                onNewConversation={(p) => {
                  if (!p) return newConversation();
                  setDraftKey((key) => key + 1);
                  const target = sidebarRoute({ project: p });
                  if (target.kind === "project") navigate(target);
                }}
                onAddProject={startAdding}
                conversationMenu={conversationMenu}
                // A project's row folds it; its page opens from here.
                projectMenu={(project) => (
                  <>
                    <OpenProjectItem href={sidebarHref({ project: project.id })} />
                    {projectMenu(project)}
                  </>
                )}
                labels={
                  {
                    newConversation: t("sessions.new"),
                    addProject: t("project.add"),
                    navigation: t("app.navigation"),
                    status: {
                      running: t("projects.running"),
                      waiting: t("projects.waiting"),
                      error: t("projects.error"),
                      unread: t("chats.unread"),
                    },
                    search: t("search.title"),
                    projects: t("projects.title"),
                    groupBy: t("app.groupBy"),
                    groupByProject: t("projects.title"),
                    groupByGroup: t("app.groupByNode"),
                    groupEmpty: t("app.groupEmpty"),
                    addProjectIn: (group) => t("project.addIn", { group }),
                    conversations: t("chats.title"),
                    noConversations: t("chats.noConversations"),
                    conversationMenu: (conversation) => t("chats.menu", { conversation }),
                    projectMenu: (project) => t("projects.menu", { name: project }),
                    newConversationIn: (project) => t("chats.newIn", { project }),
                    showAll: (n) => t("chats.showAll", { n }),
                    showLess: t("chats.showLess"),
                    childCount: (n, running) =>
                      `${t("chats.children", { n })} · ${t("sidebar.running", { n: running })}`,
                    hideChildren: (conversation, n) => t("chats.hideChildren", { conversation, n }),
                    showChildren: (conversation, n) => t("chats.showChildren", { conversation, n }),
                    hideProject: (project) => t("chats.hideProject", { project }),
                    showProject: (project) => t("chats.showProject", { project }),
                    unavailable: (reason) =>
                      t("chats.unavailableReason", { reason: privateText(reason, masked) }),
                    resize: t("app.resizeSidebar"),
                  } satisfies AgentAppSidebarLabels
                }
              />
            ) : (
              <AreaSidebar
                area={area}
                route={route}
                nodes={nodes}
                models={models}
                selected={selected.entry.key}
                entryKey={entryKey}
                header={sidebarHeader}
                onSearch={() => setSearching(true)}
                onNewConversation={newConversation}
                labels={{
                  newConversation: t("sessions.new"),
                  navigation: t("app.navigation"),
                  search: t("search.title"),
                  resize: t("app.resizeSidebar"),
                }}
              />
            )
          }
          shellBar={shellBar}
          {...(shellBar
            ? {
                onPanelTrigger: setPanelTrigger,
                defaultSidebarWidth: barSidebarWidth,
                minMainWidthBesideSidebar: barMainWidth,
              }
            : {})}
          rail={
            shellBar ? undefined : (
              <WorkspaceRail
                labels={railLabels}
                onLabelsChange={(shown) => {
                  rememberRailLabels(shown);
                  setRailLabels(shown);
                }}
                area={area}
                nodes={nodes}
                entryKey={entryKey}
                // Both the phone invite and the handoff can expose a pairing code.
                {...(phone || masked ? {} : { invite: entry.client })}
                handoff={
                  session && !session.nativeTerminal && !temporary
                    ? { client, session: session.id, machine: selected.entry }
                    : undefined
                }
              />
            )
          }
          // The app's back and forward go through its own pages, in a window
          // or a browser's tab; a phone has the browser's; the iOS app's bar
          // has its own.
          {...(desktopWindow() || !phone
            ? {
                titlebar: shellBar || {
                  back: { onClick: () => window.history.back(), disabled: !backForward.back },
                  forward: {
                    onClick: () => window.history.forward(),
                    disabled: !backForward.forward,
                  },
                },
              }
            : {})}
          labels={
            {
              skip: t("app.skip"),
              toggleSidebar: t("app.toggleSidebar"),
              back: t("app.back"),
              forward: t("app.forward"),
            } satisfies AgentAppLabels
          }
        >
          {shellBar && (
            <ShellBar
              area={area}
              projectPage={projectPage(route, routeNode)}
              panel={panelTrigger}
              nodes={nodes}
              entryKey={entryKey}
            />
          )}
          <MessageParties nodes={nodes} models={models} entry={entryKey}>
            <ImagesContext value={images}>
              <FilesContext value={files}>
                <FaviconsContext value={favicons}>
                  <PreviewPanels
                    nodeKey={selected.entry.key}
                    client={client}
                    session={session?.id}
                    allowTerminal={!temporary}
                    liveAgentTerminal={Boolean(
                      session &&
                        !session.nativeTerminal &&
                        !session.unlisted &&
                        agents.find((a) => a.id === session.agent)?.liveTerminal,
                    )}
                    allowNodePath={!temporary}
                    onNodeMachine={desktopWindow() && selected.entry.key === entryKey}
                  >
                    {error && (
                      <Alert variant="destructive" className="min-w-0">
                        <AlertDescription className="min-w-0 wrap-anywhere">
                          {privateText(error, masked)}
                        </AlertDescription>
                      </Alert>
                    )}
                    <ConnectionGate
                      key={selected.entry.key}
                      // A machine's page says itself that it is offline, and
                      // leads to the others.
                      synced={open || model.synced}
                      state={open ? "connected" : selected.entry.state}
                      offline={
                        unreachable && (
                          <EmptyNote
                            label={
                              <Masked
                                value={t("machine.offlineNamed", { name: selected.entry.name })}
                                replacement={t("machine.offlineNamed", { name: "***" })}
                              />
                            }
                          >
                            {outOfReach(nodes.map((n) => n.entry)) && <PairAgain />}
                          </EmptyNote>
                        )
                      }
                    >
                      <MentionConversations value={mentions}>
                        <BridgeNodes value={bridgeNodes}>
                          <LocalPathShowing.Provider value={route.kind === "conversation"}>
                            <Suspense
                              fallback={
                                <Empty>
                                  <Spinner />
                                </Empty>
                              }
                            >
                              <ComposerFocusCovered
                                value={
                                  searching ||
                                  adding !== null ||
                                  renaming !== undefined ||
                                  archiving !== undefined ||
                                  pairings.some(({ row }) => row.expiresMs > BigInt(Date.now()))
                                }
                              >
                                {main}
                              </ComposerFocusCovered>
                            </Suspense>
                          </LocalPathShowing.Provider>
                        </BridgeNodes>
                      </MentionConversations>
                    </ConnectionGate>
                  </PreviewPanels>
                </FaviconsContext>
              </FilesContext>
            </ImagesContext>
          </MessageParties>
        </AgentApp>
        {approval}
        {nodes.map(({ entry }) => {
          const model = models.get(entry.key);
          return (
            model && (
              <NodeNotices
                key={entry.key}
                model={model}
                links={permanent}
                node={entry.key}
                primary={entry.key === entryKey}
                viewing={
                  selected.entry.key === entry.key && route.kind === "conversation"
                    ? route.id
                    : undefined
                }
              />
            )
          );
        })}
        <SearchDialog
          open={searching}
          onOpenChange={setSearching}
          rows={draftRows}
          sessions={views.sessions}
          machines={nodes.map((n) => ({ key: n.entry.key, name: n.entry.name, os: n.entry.os }))}
          nodeKey={selected.entry.key}
          onProject={(row) => {
            if (row.listed)
              navigate({
                kind: "project",
                path: row.path,
                ...(row.node.key === entryKey ? {} : { node: row.node.key }),
              });
            else void addAndOpen(row.path, row.node.key);
          }}
          onConversation={(id) => navigate(sidebarRoute({ conversation: id }))}
          onAddPath={(path) => void addAndOpen(path, selected.entry.key)}
          onMessages={(text) => navigate({ kind: "search", text })}
        />
        <ProjectDialog
          key={addingOn}
          client={nodes.find((n) => n.entry.key === addingOn)?.client ?? client}
          rows={draftRows}
          nodeKey={addingOn}
          project={addingOn === selected.entry.key ? draftProject : null}
          open={adding !== null}
          onOpenChange={(open) => {
            if (!open) setAdding(null);
          }}
          onPick={(path) => {
            rememberProject(addingOn, path);
            navigate({
              kind: "project",
              path,
              ...(addingOn === entryKey ? {} : { node: addingOn }),
            });
          }}
          onOpenPath={(path) => addAndOpen(path, addingOn)}
        />
        <ArchiveDialog
          open={archiving !== undefined}
          review={archiving}
          onClose={() => setArchiving(undefined)}
          onConfirm={() => {
            setArchiving(undefined);
            if (archiving) void archive(archiving.id, archiving);
          }}
        />
        <RenameDialog
          session={views.sessions.find((s) => s.id === renaming)?.row}
          commands={
            models.get(views.sessions.find((s) => s.id === renaming)?.node.key ?? "")?.commands ??
            commands
          }
          onClose={() => setRenaming(undefined)}
        />
      </FoldProvider>
    </ProjectLabelContext>
  );
}

// ownNodeOf is a Node as its agents' own configurations are listed.
const ownNodeOf = (
  entry: { key: string; name: string; os?: string | undefined },
  agents: Agent[],
  entryKey: string,
): OwnNode => ({
  key: entry.key,
  ...(entry.key === entryKey ? {} : { route: entry.key }),
  name: entry.name,
  ...(entry.os ? { os: entry.os } : {}),
  agents,
});

function SharedConversation({
  id,
  nodes,
  guests,
  catalog,
}: {
  id: string;
  nodes: NodeClient[];
  guests: GuestConnections;
  catalog: ReturnType<typeof useSharedCatalog>;
}) {
  const { rows, synced } = catalog;
  const row = rows.find((row) => row.id === id);
  if (!row && !synced) return <AgentAppHeader />;
  return row ? (
    <GuestConversation shared={row.shared} guests={guests} />
  ) : (
    <>
      <AgentAppHeader />
      <Empty>
        <EmptyHeader>
          <EmptyDescription>
            {t(
              nodes.some((n) => n.entry.state === "connected")
                ? "sessions.missing"
                : "guest.offline",
            )}
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    </>
  );
}

// looseDirs are a Node's directories of conversations in no project: its
// own for one, and the home directory.
function looseDirs(model: NodeModel | undefined): Set<string> {
  return new Set(
    [...(model?.sessions ?? []), ...(model?.history ?? [])]
      .filter((s) => s.home || ("scratch" in s && s.scratch))
      .map((s) => s.cwd),
  );
}
