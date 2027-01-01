import type { PastSession } from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Badge,
  Button,
  Icon,
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
  Tabs,
  TabsList,
  TabsTrigger,
  Text,
} from "agentui/native";
import { batch, computed, effect, type JSX, platform, Scroll, signal, View } from "nsh";
import {
  type ArchivedProjectGroup,
  archivedAtHome,
  archivedInRemovedProjects,
  filterArchivedProjectGroups,
  filterPast,
} from "../client/archived-sessions.ts";
import type { Snapshot } from "../client/client.ts";
import type { NetworkStore } from "../client/network-store.ts";
import { nodeConnection } from "../client/node-connection.ts";
import type { HomeGroupIds, NodeHomeIndex } from "../client/node-home.ts";
import type { ConnectionPhase } from "../client/node-state.ts";
import type { NodeStore } from "../client/node-store.ts";
import { reuse } from "../client/reuse.ts";
import type { Route } from "../shared/network.ts";
import { ConnectionMark } from "./ConnectionMark.tsx";
import { ConversationLines, IndexedConversationLines } from "./ConversationLines.tsx";
import {
  type ConversationGroup,
  type ConversationRow,
  conversationGroups,
  conversationRows,
} from "./conversationRows.ts";
import { type HomeProject, homeProjects } from "./homeProjects.ts";
import { homeSessions, keepOrder } from "./homeSessions.ts";
import { sharedText, t } from "./messages.ts";
import { NodeIcon } from "./NodeIcon.tsx";
import { type PageMention, PageMentions, type PageMentionsAnswer } from "./PageMentions.tsx";
import { PastList, ProjectRestoreBanners, type ProjectRestoreFailure } from "./PastList.tsx";
import { IndexedProjectLines, ProjectLines } from "./ProjectLines.tsx";

const INITIAL_HOME_ROWS = 30;
const INITIAL_REMOVED_PROJECT_GROUPS = 10;

function HomeArchivedSections(props: {
  noProject: readonly PastSession[];
  removedProjects: readonly ArchivedProjectGroup[];
  resetKey: string;
  restoreFailures?: readonly ProjectRestoreFailure[];
  retryingRestoreIds?: ReadonlySet<string>;
  onRetryRestore?: (failure: ProjectRestoreFailure) => void;
  onOpenRestoredSession?: (sessionId: string) => void;
  onDismissRestoreFailure?: (failure: ProjectRestoreFailure) => void;
  unarchivingIds?: ReadonlySet<string>;
  onPast?: (entry: PastSession) => void;
  onUnarchivePast?: (entry: PastSession) => void;
  onForkPast?: (entry: PastSession) => void;
  onProject: (path: string) => void;
  onArchive?: () => void;
}) {
  const groupLimit = signal(INITIAL_REMOVED_PROJECT_GROUPS);
  let lastReset = props.resetKey;
  effect(() => {
    const next = props.resetKey;
    if (next === lastReset) return;
    lastReset = next;
    groupLimit.set(INITIAL_REMOVED_PROJECT_GROUPS);
  });
  return (
    <>
      <If when={(props.restoreFailures?.length ?? 0) > 0}>
        <ProjectRestoreBanners
          failures={props.restoreFailures ?? []}
          retryingIds={props.retryingRestoreIds}
          onRetry={props.onRetryRestore}
          onOpenSession={props.onOpenRestoredSession}
          onDismiss={props.onDismissRestoreFailure}
        />
      </If>
      <If when={props.noProject.length > 0}>
        <AgentAppProjectSection
          title={t("past.homeTitle")}
          action={
            props.onArchive ? (
              <Button variant="ghost" size="xs" onPress={props.onArchive}>
                {t("archive.title")}
              </Button>
            ) : undefined
          }
        >
          <PastList
            entries={props.noProject}
            resetKey={props.resetKey}
            unarchivingIds={props.unarchivingIds}
            onOpen={props.onPast}
            onUnarchive={props.onUnarchivePast}
            onFork={props.onForkPast}
          />
        </AgentAppProjectSection>
      </If>
      <If when={props.removedProjects.length > 0}>
        <AgentAppProjectSection
          title={t("past.removedProjectsTitle")}
          action={
            props.onArchive && props.noProject.length === 0 ? (
              <Button variant="ghost" size="xs" onPress={props.onArchive}>
                {t("archive.title")}
              </Button>
            ) : undefined
          }
        >
          <Each of={props.removedProjects.slice(0, groupLimit())} key={(group) => group.path}>
            {(group) => (
              <View class="gap-1">
                <View class="flex-row items-center justify-between gap-2">
                  <View class="flex-1 min-w-0 flex-row items-center gap-1.5">
                    <Icon name="Folder01" tone="muted" />
                    <Text size="xs" class="shrink-0 font-medium">
                      {group().name}
                    </Text>
                    <Text size="xs" tone="muted" class="flex-1 truncate">
                      {group().path}
                    </Text>
                  </View>
                  <If when={!group().removed}>
                    <Button variant="ghost" size="xs" onPress={() => props.onProject(group().path)}>
                      {t("past.openProject")}
                    </Button>
                  </If>
                </View>
                <PastList
                  entries={group().entries}
                  pageSize={10}
                  resetKey={props.resetKey}
                  unarchivingIds={props.unarchivingIds}
                  onOpen={props.onPast}
                  onUnarchive={props.onUnarchivePast}
                  onFork={props.onForkPast}
                />
              </View>
            )}
          </Each>
          <If when={props.removedProjects.length > groupLimit()}>
            <Button
              variant="ghost"
              size="xs"
              onPress={() => groupLimit.set(groupLimit() + INITIAL_REMOVED_PROJECT_GROUPS)}
            >
              {t("past.showMore")}
            </Button>
          </If>
        </AgentAppProjectSection>
      </If>
    </>
  );
}

function MachineTabs(props: {
  value: string;
  onNode: (id: string) => void;
  children: JSX.Element;
}) {
  const tabs = () => (
    <Tabs value={props.value} onValueChange={({ value }) => props.onNode(value)}>
      <TabsList variant="line">{props.children}</TabsList>
    </Tabs>
  );
  if (platform.os !== "android") return tabs();
  return (
    <Scroll horizontal class="h-9 w-full shrink-0" keyboardShouldPersistTaps="handled">
      {tabs()}
    </Scroll>
  );
}

const tabClass = platform.os === "android" ? "flex-none" : undefined;

function StoreNodeTab(props: { nodeKey: string; network: () => NetworkStore }) {
  const name = signal("");
  const os = signal("");
  const conn = signal<ConnectionPhase>("connecting");
  const visibleProjects = signal(0);
  effect(() => {
    const node = props.network().node(props.nodeKey);
    if (!node) return;
    const u1 = node.connection.watchField("name", name.set, true);
    const u2 = node.connection.watchField("os", os.set, true);
    const u3 = node.connection.watchField("connection", conn.set, true);
    const u4 = node.projects.watchCount("visible", visibleProjects.set, true);
    return () => {
      u1();
      u2();
      u3();
      u4();
    };
  });
  return (
    <TabsTrigger class={tabClass} value={props.nodeKey}>
      <View class="flex-row items-center gap-1.5">
        <NodeIcon os={os()} />
        <Text>{name() || props.nodeKey.slice(0, 12)}</Text>
      </View>
      <Badge variant="secondary">
        {conn() !== "connected"
          ? conn() === "connecting"
            ? t("connection.connecting")
            : "Offline"
          : String(visibleProjects())}
      </Badge>
    </TabsTrigger>
  );
}

function StoreHomePage(props: {
  network: NetworkStore;
  onVisibleProjects?: (node: string, paths: readonly string[]) => void;
  composer: JSX.Element;
  onNode: (id: string) => void;
  onSession: (id: string) => void;
  branches: ReadonlyMap<string, string>;
  onProject: (path: string) => void;
  onAddProject: () => void;
  projectMenu: (project: HomeProject) => JSX.Element;
  history?: readonly PastSession[];
  restoreFailures?: readonly ProjectRestoreFailure[];
  retryingRestoreIds?: ReadonlySet<string>;
  onRetryRestore?: (failure: ProjectRestoreFailure) => void;
  onDismissRestoreFailure?: (failure: ProjectRestoreFailure) => void;
  unarchivingIds?: ReadonlySet<string>;
  onPast?: (entry: PastSession) => void;
  onUnarchivePast?: (entry: PastSession) => void;
  onForkPast?: (entry: PastSession) => void;
  onArchive?: () => void;
  mentions?: PageMentionsAnswer;
  onSearch?: (query: string) => void;
  onOpenMention?: (mention: PageMention) => void;
}) {
  const query = signal("");
  const now = Date.now();
  const nodeKeys = signal<readonly string[]>(props.network.nodeKeys);
  const activeNode = signal<NodeStore | undefined>(props.network.activeNode());

  effect(() => {
    const net = props.network;
    const u1 = net.watchNodeOrder(nodeKeys.set, true);
    const u2 = net.watchActiveNode(activeNode.set, true);
    return () => {
      u1();
      u2();
    };
  });

  // Per-field connection signals for the focused Node only: an rtt tick never
  // triggers any list or row recalculation.
  const nodeName = signal("");
  const nodeOS = signal("");
  const connected = signal(false);
  const connPhase = signal<ConnectionPhase>("connecting");
  const route = signal<Route | undefined>(undefined);
  const rtt = signal<number | undefined>(undefined);

  // Fine-grained order signals from the active Node's resident NodeHomeIndex.
  const activeIndex = signal<NodeHomeIndex | undefined>(undefined);
  const pressingIds = signal<readonly string[]>([]);
  const looseGroups = signal<readonly HomeGroupIds[]>([]);
  const projectIds = signal<readonly string[]>([]);
  const projectLimit = signal(INITIAL_HOME_ROWS);
  const looseLimit = signal(INITIAL_HOME_ROWS);
  const pressingLimit = signal(INITIAL_HOME_ROWS);
  const filterRevision = signal(0);
  const archiveRevision = signal(0);
  let revision = 0;
  let archiveVersion = 0;
  effect(() => {
    const q = query().trim();
    projectLimit.set(INITIAL_HOME_ROWS);
    looseLimit.set(INITIAL_HOME_ROWS);
    pressingLimit.set(INITIAL_HOME_ROWS);
    if (q) return activeIndex()?.watchMatches(q, () => filterRevision.set(++revision));
  });
  let lastHomeNodeKey = activeNode()?.key ?? "";

  effect(() => {
    const node = activeNode();
    const nextKey = node?.key ?? "";
    const nodeChanged = nextKey !== lastHomeNodeKey;
    lastHomeNodeKey = nextKey;
    if (!node) {
      batch(() => {
        nodeName.set("");
        nodeOS.set("");
        connected.set(false);
        connPhase.set("connecting");
        route.set(undefined);
        rtt.set(undefined);
        activeIndex.set(undefined);
        pressingIds.set([]);
        looseGroups.set([]);
        projectIds.set([]);
        projectLimit.set(INITIAL_HOME_ROWS);
        pressingLimit.set(INITIAL_HOME_ROWS);
        looseLimit.set(INITIAL_HOME_ROWS);
        if (nodeChanged && query()) query.set("");
      });
      if (nodeChanged) props.onSearch?.("");
      return;
    }
    const idx = node.home(now);
    batch(() => {
      nodeName.set(node.connection.name);
      nodeOS.set(node.connection.os);
      connected.set(node.connection.connected);
      connPhase.set(node.connection.connection);
      route.set(node.connection.route);
      rtt.set(node.connection.rtt);
      activeIndex.set(idx);
      pressingIds.set(idx.pressingIds);
      looseGroups.set(idx.looseGroups);
      projectIds.set(idx.projectIds);
      if (nodeChanged) {
        projectLimit.set(INITIAL_HOME_ROWS);
        pressingLimit.set(INITIAL_HOME_ROWS);
        looseLimit.set(INITIAL_HOME_ROWS);
      }
      if (nodeChanged && query()) query.set("");
    });
    if (nodeChanged) props.onSearch?.("");
    const u1 = node.connection.watchField("name", nodeName.set);
    const u2 = node.connection.watchField("os", nodeOS.set);
    const u3 = node.connection.watchField("connected", connected.set);
    const u4 = node.connection.watchField("connection", connPhase.set);
    const u5 = node.connection.watchField("route", route.set);
    const u6 = node.connection.watchField("rtt", rtt.set);
    // The ordering belongs to this visit, never to the shared Node index.
    let active = idx.pressingIds;
    let paths = idx.projectIds;
    const u7 = idx.watchPressing((next) => {
      active = platform.os === "android" ? keepOrder(active, next) : next;
      pressingIds.set(active);
    });
    const u8 = idx.watchLoose(looseGroups.set);
    const u9 = idx.watchProjectOrder((next) => {
      paths = platform.os === "android" ? keepOrder(paths, next) : next;
      projectIds.set(paths);
    });
    const unlistedIds = new Set<string>();
    for (const session of node.sessions.entries.values()) {
      if (session.unlisted) unlistedIds.add(session.id);
    }
    const listedProjectPaths = new Set<string>();
    for (const project of node.projects.entries.values()) {
      if (!project.hidden) listedProjectPaths.add(project.path);
    }
    archiveRevision.set(++archiveVersion);
    // Only recompute archived sections when an archived session or project
    // visibility changes, keeping active-turn streaming O(1).
    const u10 = node.sessions.watchChangedIds((ids) => {
      let changed = false;
      for (const id of ids) {
        const session = node.sessions.get(id);
        const nowUnlisted = Boolean(session?.unlisted);
        const wasUnlisted = unlistedIds.has(id);
        if (nowUnlisted || wasUnlisted) {
          if (nowUnlisted) unlistedIds.add(id);
          else unlistedIds.delete(id);
          changed = true;
        }
      }
      if (changed) archiveRevision.set(++archiveVersion);
    });
    const u11 = node.projects.watchChangedIds((projectPaths) => {
      let changed = false;
      for (const path of projectPaths) {
        const project = node.projects.get(path);
        const nowListed = Boolean(project && !project.hidden);
        if (nowListed !== listedProjectPaths.has(path)) {
          if (nowListed) listedProjectPaths.add(path);
          else listedProjectPaths.delete(path);
          changed = true;
        }
      }
      if (changed) archiveRevision.set(++archiveVersion);
    });
    return () => {
      u1();
      u2();
      u3();
      u4();
      u5();
      u6();
      u7();
      u8();
      u9();
      u10();
      u11();
    };
  });

  const shownPressing = computed(() => {
    const idx = activeIndex();
    const ids = pressingIds();
    const q = query().trim();
    if (q) filterRevision();
    return !q || !idx ? ids : idx.filteredPressing(q);
  });
  const shownLoose = computed(() => {
    const idx = activeIndex();
    const groups = looseGroups();
    const q = query().trim();
    if (q) filterRevision();
    return !q || !idx ? groups : idx.filteredLoose(q);
  });
  const shownProjects = computed(() => {
    const idx = activeIndex();
    const paths = projectIds();
    const q = query().trim();
    return !q || !idx ? paths : idx.filteredProjects(q);
  });
  const visibleProjects = computed(() => {
    const all = shownProjects();
    return all.length <= projectLimit() ? all : all.slice(0, projectLimit());
  });
  effect(() => props.onVisibleProjects?.(activeNode()?.key ?? "", visibleProjects()));
  const totalLooseCount = computed(() =>
    shownLoose().reduce((sum, group) => sum + group.ids.length, 0),
  );
  const visibleLoose = computed(() => {
    const all = shownLoose();
    let remaining = looseLimit();
    const out: HomeGroupIds[] = [];
    for (const group of all) {
      if (remaining <= 0) break;
      const ids = group.ids.length <= remaining ? group.ids : group.ids.slice(0, remaining);
      remaining -= ids.length;
      if (ids.length > 0) out.push({ key: group.key, ids });
    }
    return out;
  });
  const noProjectArchived = computed(() => {
    archiveRevision();
    const node = activeNode();
    return node ? archivedAtHome(props.history ?? [], node.sessions.list) : [];
  });
  const removedProjectArchived = computed(() => {
    archiveRevision();
    const node = activeNode();
    return node
      ? archivedInRemovedProjects(props.history ?? [], node.sessions.list, node.projects.list)
      : [];
  });
  const shownNoProjectArchived = computed(() =>
    filterPast(noProjectArchived(), query(), t("session.untitled")),
  );
  const shownRemovedProjectArchived = computed(() =>
    filterArchivedProjectGroups(removedProjectArchived(), query(), t("session.untitled")),
  );
  const archiveResetKey = computed(() => `${activeNode()?.key ?? ""}\0${query().trim()}`);
  const projectName = (path: string) => path.split(/[\\/]/).filter(Boolean).at(-1) || path;

  return (
    <AgentAppPage
      tabs={
        <If when={nodeKeys().length > 1}>
          <MachineTabs value={activeNode()?.key ?? ""} onNode={props.onNode}>
            <Each of={nodeKeys()} key={(key) => key}>
              {(key) => <StoreNodeTab nodeKey={key()} network={() => props.network} />}
            </Each>
          </MachineTabs>
        </If>
      }
      title={nodeName() || "Node"}
      actions={
        <View class="flex-row items-center gap-2">
          <NodeIcon os={nodeOS()} />
          <ConnectionMark state={connected() ? "connected" : connPhase()} />
          <If when={connected() && route()}>
            <Icon
              tone="muted"
              name={
                route()?.kind === "relayed"
                  ? "Globe02"
                  : route()?.kind === "forwarded"
                    ? "Route01"
                    : "Wifi01"
              }
            />
          </If>
          <Text tone="muted" size="sm">
            {connected()
              ? route()?.kind === "direct"
                ? "Direct"
                : route()?.kind === "relayed"
                  ? "Relayed"
                  : route()?.kind === "forwarded"
                    ? "Forwarded"
                    : "Connected"
              : connPhase() === "connecting"
                ? t("connection.connecting")
                : "Offline"}
            {connected() && rtt() ? ` · ${Math.max(1, Math.round(rtt()!))} ms` : ""}
          </Text>
        </View>
      }
      footer={props.composer}
    >
      <InputGroup size={platform.idiom === "phone" ? "lg" : "default"}>
        <InputGroupAddon>
          <Icon name="Search01" tone="muted" />
        </InputGroupAddon>
        <InputGroupInput
          style={platform.os === "android" ? { boxShadow: "none" } : undefined}
          placeholder="Search"
          accessibilityLabel="Search"
          value={query()}
          onValueChange={(event) => {
            const value = event.value.slice(0, 256);
            query.set(value);
            props.onSearch?.(value);
          }}
        />
      </InputGroup>
      <If when={Boolean(activeIndex()) && shownPressing().length > 0}>
        <AgentAppProjectSection title={sharedText("project.attention")}>
          <IndexedConversationLines
            ids={shownPressing().slice(0, pressingLimit())}
            index={activeIndex()!}
            nodeKey={activeNode()?.key ?? ""}
            now={now}
            showStatus
            place={(row) =>
              row.session.scratch || row.session.home
                ? sharedText("draft.none")
                : projectName(row.session.checkout || row.session.cwd)
            }
            onSelect={props.onSession}
          />
          <If when={shownPressing().length > pressingLimit()}>
            <Button
              variant="ghost"
              size="xs"
              onPress={() => pressingLimit.set(pressingLimit() + INITIAL_HOME_ROWS)}
            >
              Show more conversations
            </Button>
          </If>
        </AgentAppProjectSection>
      </If>
      <If when={!query().trim() || shownProjects().length > 0}>
        <AgentAppProjectSection
          title={sharedText("projects.title")}
          action={
            <Button variant="ghost" size="xs" onPress={props.onAddProject}>
              <Icon name="PlusSign" />
              {sharedText("project.add")}
            </Button>
          }
        >
          <If
            when={Boolean(activeIndex()) && shownProjects().length > 0}
            else={
              <Text tone="muted" size="sm">
                {sharedText("projects.noneHint")}
              </Text>
            }
          >
            <IndexedProjectLines
              paths={visibleProjects()}
              index={activeIndex()!}
              nodeKey={activeNode()?.key ?? ""}
              branches={props.branches}
              now={now}
              onSelect={props.onProject}
              menu={props.projectMenu}
            />
            <If when={shownProjects().length > projectLimit()}>
              <Button
                variant="ghost"
                size="xs"
                onPress={() => projectLimit.set(projectLimit() + INITIAL_HOME_ROWS)}
              >
                {`Show more projects (${shownProjects().length - projectLimit()} left)`}
              </Button>
            </If>
          </If>
        </AgentAppProjectSection>
      </If>
      <If when={Boolean(activeIndex()) && visibleLoose().length > 0}>
        <AgentAppProjectSection title={sharedText("machine.loose")}>
          <Each of={visibleLoose()} key={(group) => group.key}>
            {(group) => (
              <View class="gap-1">
                <Text size="xs" tone="muted">
                  {t(`project.${group().key}` as "project.today")}
                </Text>
                <IndexedConversationLines
                  ids={group().ids}
                  index={activeIndex()!}
                  nodeKey={activeNode()?.key ?? ""}
                  now={now}
                  showStatus={false}
                  onSelect={props.onSession}
                />
              </View>
            )}
          </Each>
          <If when={totalLooseCount() > looseLimit()}>
            <Button
              variant="ghost"
              size="xs"
              onPress={() => looseLimit.set(looseLimit() + INITIAL_HOME_ROWS)}
            >
              {`Show more conversations (${totalLooseCount() - looseLimit()} left)`}
            </Button>
          </If>
        </AgentAppProjectSection>
      </If>
      <HomeArchivedSections
        noProject={shownNoProjectArchived()}
        removedProjects={shownRemovedProjectArchived()}
        resetKey={archiveResetKey()}
        restoreFailures={props.restoreFailures}
        retryingRestoreIds={props.retryingRestoreIds}
        onRetryRestore={props.onRetryRestore}
        onOpenRestoredSession={props.onSession}
        onDismissRestoreFailure={props.onDismissRestoreFailure}
        unarchivingIds={props.unarchivingIds}
        onPast={props.onPast}
        onUnarchivePast={props.onUnarchivePast}
        onForkPast={props.onForkPast}
        onProject={props.onProject}
        onArchive={props.onArchive}
      />
      <PageMentions
        query={query()}
        mentions={props.mentions}
        titles={
          shownPressing().length +
          shownProjects().length +
          shownLoose().length +
          shownNoProjectArchived().length +
          shownRemovedProjectArchived().length
        }
        onOpen={props.onOpenMention}
      />
    </AgentAppPage>
  );
}

function SnapshotHomePage(props: {
  state: Snapshot;
  composer: JSX.Element;
  onNode: (id: string) => void;
  onSession: (id: string) => void;
  branches: ReadonlyMap<string, string>;
  onProject: (path: string) => void;
  onAddProject: () => void;
  projectMenu: (project: HomeProject) => JSX.Element;
  history?: readonly PastSession[];
  restoreFailures?: readonly ProjectRestoreFailure[];
  retryingRestoreIds?: ReadonlySet<string>;
  onRetryRestore?: (failure: ProjectRestoreFailure) => void;
  onDismissRestoreFailure?: (failure: ProjectRestoreFailure) => void;
  unarchivingIds?: ReadonlySet<string>;
  onPast?: (entry: PastSession) => void;
  onUnarchivePast?: (entry: PastSession) => void;
  onForkPast?: (entry: PastSession) => void;
  onArchive?: () => void;
  mentions?: PageMentionsAnswer;
  onSearch?: (query: string) => void;
  onOpenMention?: (mention: PageMention) => void;
}) {
  const query = signal("");
  const limit = signal(INITIAL_HOME_ROWS);
  const more = () => limit.set(limit() + INITIAL_HOME_ROWS);
  let lastSnapshotNode = props.state.nodeId;
  effect(() => {
    const nextNode = props.state.nodeId;
    if (nextNode === lastSnapshotNode) return;
    lastSnapshotNode = nextNode;
    limit.set(INITIAL_HOME_ROWS);
    if (query()) query.set("");
    props.onSearch?.("");
  });
  const now = Date.now();
  const machines = computed(() => props.state.topology);
  const sessions = computed(() => props.state.sessions);
  const requests = computed(() => props.state.requests);
  const usage = computed(() => props.state.usage);
  const saved = computed(() => props.state.projects);
  const rows = computed(() => conversationRows(sessions(), requests(), usage(), false));
  const shown = computed(
    () => new Set(homeSessions(sessions(), requests(), query()).map((session) => session.id)),
  );
  const groups = computed((previous: ConversationGroup[] | undefined) =>
    reuse(
      previous,
      conversationGroups(
        rows()
          .filter((row) => shown().has(row.session.id))
          .sort((a, b) => b.active - a.active),
        now,
      ),
    ),
  );
  let scope = "";
  const pressing = computed((previous: ConversationRow[] | undefined) => {
    const next = groups().find((group) => group.key === "now")?.rows ?? [];
    if (platform.os !== "android") return next;
    const key = JSON.stringify([props.state.nodeId, query()]);
    const reset = scope !== key;
    scope = key;
    if (reset || !previous?.length) return next;
    const byId = new Map(next.map((row) => [row.session.id, row]));
    return keepOrder(
      previous.map((row) => row.session.id),
      [...byId.keys()],
    ).map((id) => byId.get(id)!);
  });
  const loose = computed(() => groups().filter((group) => group.key !== "now"));
  const projects = computed((previous: HomeProject[] | undefined) =>
    reuse(previous, homeProjects(saved(), rows(), query())),
  );
  const shownNoProjectArchived = computed(() =>
    filterPast(archivedAtHome(props.history ?? [], sessions()), query(), t("session.untitled")),
  );
  const shownRemovedProjectArchived = computed(() =>
    filterArchivedProjectGroups(
      archivedInRemovedProjects(props.history ?? [], sessions(), saved()),
      query(),
      t("session.untitled"),
    ),
  );
  const archiveResetKey = computed(() => `${props.state.nodeId}\0${query().trim()}`);
  const projectName = (path: string) => path.split(/[\\/]/).filter(Boolean).at(-1) || path;
  return (
    <AgentAppPage
      tabs={
        <If when={machines().length > 1}>
          <MachineTabs value={props.state.nodeId} onNode={props.onNode}>
            <Each of={machines()} key={(machine) => machine.id}>
              {(machine) => (
                <TabsTrigger class={tabClass} value={machine().id}>
                  <View class="flex-row items-center gap-1.5">
                    <NodeIcon os={machine().os} />
                    <Text>{machine().name}</Text>
                  </View>
                  <Badge variant="secondary">
                    {machine().connection !== "connected"
                      ? machine().connection === "connecting"
                        ? t("connection.connecting")
                        : "Offline"
                      : String(
                          (machine().id === props.state.nodeId
                            ? props.state.projects
                            : (props.state.sidebarNodes.find((node) => node.key === machine().id)
                                ?.projects ?? [])
                          ).filter((project) => !project.hidden).length,
                        )}
                  </Badge>
                </TabsTrigger>
              )}
            </Each>
          </MachineTabs>
        </If>
      }
      title={props.state.nodeName}
      actions={
        <View class="flex-row items-center gap-2">
          <NodeIcon os={props.state.nodeOS} />
          <ConnectionMark state={nodeConnection(props.state)} />
          <If when={props.state.connected && props.state.route}>
            <Icon
              tone="muted"
              name={
                props.state.route?.kind === "relayed"
                  ? "Globe02"
                  : props.state.route?.kind === "forwarded"
                    ? "Route01"
                    : "Wifi01"
              }
            />
          </If>
          <Text tone="muted" size="sm">
            {props.state.connected
              ? props.state.route?.kind === "direct"
                ? "Direct"
                : props.state.route?.kind === "relayed"
                  ? "Relayed"
                  : props.state.route?.kind === "forwarded"
                    ? "Forwarded"
                    : "Connected"
              : nodeConnection(props.state) === "connecting"
                ? t("connection.connecting")
                : "Offline"}
            {props.state.connected && props.state.rtt
              ? ` · ${Math.max(1, Math.round(props.state.rtt))} ms`
              : ""}
          </Text>
        </View>
      }
      footer={props.composer}
    >
      <InputGroup size={platform.idiom === "phone" ? "lg" : "default"}>
        <InputGroupAddon>
          <Icon name="Search01" tone="muted" />
        </InputGroupAddon>
        <InputGroupInput
          style={platform.os === "android" ? { boxShadow: "none" } : undefined}
          placeholder="Search"
          accessibilityLabel="Search"
          value={query()}
          onValueChange={(event) => {
            const value = event.value.slice(0, 256);
            query.set(value);
            limit.set(INITIAL_HOME_ROWS);
            props.onSearch?.(value);
          }}
        />
      </InputGroup>
      <If when={pressing().length > 0}>
        <AgentAppProjectSection title={sharedText("project.attention")}>
          <ConversationLines
            rows={pressing().slice(0, limit())}
            now={now}
            place={(row) =>
              row.session.scratch || row.session.home
                ? sharedText("draft.none")
                : projectName(row.session.checkout || row.session.cwd)
            }
            onSelect={props.onSession}
          />
        </AgentAppProjectSection>
      </If>
      <If when={!query().trim() || projects().length > 0}>
        <AgentAppProjectSection
          title={sharedText("projects.title")}
          action={
            <Button variant="ghost" size="xs" onPress={props.onAddProject}>
              <Icon name="PlusSign" />
              {sharedText("project.add")}
            </Button>
          }
        >
          <If
            when={projects().length > 0}
            else={
              <Text tone="muted" size="sm">
                {sharedText("projects.noneHint")}
              </Text>
            }
          >
            <ProjectLines
              projects={projects().slice(0, limit())}
              branches={props.branches}
              now={now}
              onSelect={props.onProject}
              menu={props.projectMenu}
            />
          </If>
        </AgentAppProjectSection>
      </If>
      <If when={loose().length > 0}>
        <AgentAppProjectSection title={sharedText("machine.loose")}>
          <Each of={loose()} key={(group) => group.key}>
            {(group) => (
              <View class="gap-1">
                <Text size="xs" tone="muted">
                  {t(`project.${group().key}` as "project.today")}
                </Text>
                <ConversationLines
                  rows={group().rows.slice(0, limit())}
                  now={now}
                  onSelect={props.onSession}
                />
              </View>
            )}
          </Each>
        </AgentAppProjectSection>
      </If>
      <If
        when={
          pressing().length > limit() ||
          projects().length > limit() ||
          loose().some((group) => group.rows.length > limit())
        }
      >
        <Button variant="ghost" size="xs" onPress={more}>
          Show more
        </Button>
      </If>
      <HomeArchivedSections
        noProject={shownNoProjectArchived()}
        removedProjects={shownRemovedProjectArchived()}
        resetKey={archiveResetKey()}
        restoreFailures={props.restoreFailures}
        retryingRestoreIds={props.retryingRestoreIds}
        onRetryRestore={props.onRetryRestore}
        onOpenRestoredSession={props.onSession}
        onDismissRestoreFailure={props.onDismissRestoreFailure}
        unarchivingIds={props.unarchivingIds}
        onPast={props.onPast}
        onUnarchivePast={props.onUnarchivePast}
        onForkPast={props.onForkPast}
        onProject={props.onProject}
        onArchive={props.onArchive}
      />
      <PageMentions
        query={query()}
        mentions={props.mentions}
        titles={
          pressing().length +
          projects().length +
          loose().length +
          shownNoProjectArchived().length +
          shownRemovedProjectArchived().length
        }
        onOpen={props.onOpenMention}
      />
    </AgentAppPage>
  );
}

export function HomePage(props: {
  state: Snapshot;
  network?: NetworkStore;
  onVisibleProjects?: (node: string, paths: readonly string[]) => void;
  composer: JSX.Element;
  onNode: (id: string) => void;
  onSession: (id: string) => void;
  branches: ReadonlyMap<string, string>;
  onProject: (path: string) => void;
  onAddProject: () => void;
  projectMenu: (project: HomeProject) => JSX.Element;
  history?: readonly PastSession[];
  restoreFailures?: readonly ProjectRestoreFailure[];
  retryingRestoreIds?: ReadonlySet<string>;
  onRetryRestore?: (failure: ProjectRestoreFailure) => void;
  onDismissRestoreFailure?: (failure: ProjectRestoreFailure) => void;
  unarchivingIds?: ReadonlySet<string>;
  onPast?: (entry: PastSession) => void;
  onUnarchivePast?: (entry: PastSession) => void;
  onForkPast?: (entry: PastSession) => void;
  onArchive?: () => void;
  // mentions are what was said on this machine that mentions the search.
  mentions?: PageMentionsAnswer;
  onSearch?: (query: string) => void;
  onOpenMention?: (mention: PageMention) => void;
}) {
  return (
    <If
      when={props.network}
      else={
        <SnapshotHomePage
          state={props.state}
          composer={props.composer}
          onNode={props.onNode}
          onSession={props.onSession}
          branches={props.branches}
          onProject={props.onProject}
          onAddProject={props.onAddProject}
          projectMenu={props.projectMenu}
          history={props.history}
          restoreFailures={props.restoreFailures}
          retryingRestoreIds={props.retryingRestoreIds}
          onRetryRestore={props.onRetryRestore}
          onDismissRestoreFailure={props.onDismissRestoreFailure}
          unarchivingIds={props.unarchivingIds}
          onPast={props.onPast}
          onUnarchivePast={props.onUnarchivePast}
          onForkPast={props.onForkPast}
          onArchive={props.onArchive}
          mentions={props.mentions}
          onSearch={props.onSearch}
          onOpenMention={props.onOpenMention}
        />
      }
    >
      <StoreHomePage
        network={props.network!}
        onVisibleProjects={props.onVisibleProjects}
        composer={props.composer}
        onNode={props.onNode}
        onSession={props.onSession}
        branches={props.branches}
        onProject={props.onProject}
        onAddProject={props.onAddProject}
        projectMenu={props.projectMenu}
        history={props.history}
        restoreFailures={props.restoreFailures}
        retryingRestoreIds={props.retryingRestoreIds}
        onRetryRestore={props.onRetryRestore}
        onDismissRestoreFailure={props.onDismissRestoreFailure}
        unarchivingIds={props.unarchivingIds}
        onPast={props.onPast}
        onUnarchivePast={props.onUnarchivePast}
        onForkPast={props.onForkPast}
        onArchive={props.onArchive}
        mentions={props.mentions}
        onSearch={props.onSearch}
        onOpenMention={props.onOpenMention}
      />
    </If>
  );
}
