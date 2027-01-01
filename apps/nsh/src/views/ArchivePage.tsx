import type { PastSession } from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Badge,
  Button,
  Icon,
  IconButton,
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
  MessageError,
  Tabs,
  TabsList,
  TabsTrigger,
  Text,
  ToggleGroup,
  ToggleGroupItem,
} from "agentui/native";
import { computed, effect, platform, Scroll, signal, View } from "nsh";
import {
  type ArchivedGroup,
  type ArchivedSortOrder,
  filterArchivedGroups,
} from "../client/archived-sessions.ts";
import { sharedText, t } from "./messages.ts";
import { NodeIcon } from "./NodeIcon.tsx";
import { PastList } from "./PastList.tsx";

const INITIAL_GROUP_LIMIT = 15;
const GROUP_PAGE_SIZE = 20;

export type ArchiveMachine = {
  readonly id: string;
  readonly name: string;
  readonly os?: string;
  readonly connected: boolean;
};

export type ArchiveRestoreFailure = {
  readonly path: string;
  readonly sessionId: string;
  readonly message: string;
};

export function ArchivePage(props: {
  nodeId: string;
  machines: readonly ArchiveMachine[];
  groups: readonly ArchivedGroup[];
  sort: ArchivedSortOrder;
  error?: string;
  restoreFailure?: ArchiveRestoreFailure;
  retryingRestore?: boolean;
  busy?: boolean;
  unarchivingIds?: ReadonlySet<string>;
  onList?: () => void;
  onNode: (id: string) => void;
  onSortChange: (sort: ArchivedSortOrder) => void;
  onDismissError?: () => void;
  onRetryRestore?: () => void;
  onOpenRestoredSession?: (sessionId: string) => void;
  onDismissRestoreFailure?: () => void;
  onOpen?: (entry: PastSession) => void;
  onUnarchive?: (entry: PastSession) => void;
  onFork?: (entry: PastSession) => void;
  onProject: (path: string) => void;
}) {
  const query = signal("");
  const groupLimit = signal(INITIAL_GROUP_LIMIT);
  const resetKey = computed(() => `${props.nodeId}\0${props.sort}\0${query().trim()}`);
  let lastReset = resetKey();
  effect(() => {
    const next = resetKey();
    if (next === lastReset) return;
    lastReset = next;
    groupLimit.set(INITIAL_GROUP_LIMIT);
  });

  const totalCount = computed(() =>
    props.groups.reduce((sum, group) => sum + group.entries.length, 0),
  );
  const filteredGroups = computed(() =>
    filterArchivedGroups(props.groups, query(), t("session.untitled")),
  );
  const tabClass = platform.os === "android" ? "flex-none" : undefined;

  const machineTabs = () => (
    <Tabs value={props.nodeId} onValueChange={({ value }) => props.onNode(value)}>
      <TabsList variant="line">
        <Each of={props.machines} key={(machine) => machine.id}>
          {(machine) => (
            <TabsTrigger class={tabClass} value={machine().id}>
              <View class="flex-row items-center gap-1.5">
                <NodeIcon os={machine().os} />
                <Text>{machine().name}</Text>
              </View>
            </TabsTrigger>
          )}
        </Each>
      </TabsList>
    </Tabs>
  );

  return (
    <AgentAppPage
      tabs={
        <If when={props.machines.length > 1}>
          <If when={platform.os === "android"} else={machineTabs()}>
            <Scroll horizontal class="h-9 w-full shrink-0" keyboardShouldPersistTaps="handled">
              {machineTabs()}
            </Scroll>
          </If>
        </If>
      }
      title={t("archive.title")}
      actions={
        <View class="flex-row items-center gap-2">
          <If when={totalCount() > 0}>
            <Badge variant="secondary">
              {t("archive.count").replace("{n}", String(totalCount()))}
            </Badge>
          </If>
          <If when={props.onList}>
            <IconButton
              icon="SidebarLeft"
              label={sharedText("app.toggleSidebar")}
              onPress={() => props.onList!()}
            />
          </If>
        </View>
      }
    >
      <If when={props.error}>
        <MessageError
          title={t("archive.unarchiveFailed")}
          description={props.error}
          action={
            props.onDismissError ? (
              <Button variant="ghost" size="sm" onPress={props.onDismissError}>
                Dismiss
              </Button>
            ) : undefined
          }
        />
      </If>
      <If when={props.restoreFailure}>
        <MessageError
          title={t("archive.restoreProjectFailed")}
          description={`${props.restoreFailure!.path}: ${props.restoreFailure!.message}`}
          action={
            <View class="flex-row flex-wrap items-center gap-1">
              <If when={props.onRetryRestore}>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={props.retryingRestore}
                  onPress={props.onRetryRestore}
                >
                  {t("archive.retryRestoreProject")}
                </Button>
              </If>
              <If when={props.onOpenRestoredSession}>
                <Button
                  variant="ghost"
                  size="sm"
                  onPress={() => props.onOpenRestoredSession?.(props.restoreFailure!.sessionId)}
                >
                  {t("archive.openConversation")}
                </Button>
              </If>
              <If when={props.onDismissRestoreFailure}>
                <Button variant="ghost" size="sm" onPress={props.onDismissRestoreFailure}>
                  Dismiss
                </Button>
              </If>
            </View>
          }
        />
      </If>
      <View class="flex-row flex-wrap items-center gap-2">
        <View class="flex-1 min-w-48">
          <InputGroup size={platform.idiom === "phone" ? "lg" : "default"}>
            <InputGroupAddon>
              <Icon name="Search01" tone="muted" />
            </InputGroupAddon>
            <InputGroupInput
              style={platform.os === "android" ? { boxShadow: "none" } : undefined}
              placeholder={t("archive.searchPlaceholder")}
              accessibilityLabel={t("archive.searchPlaceholder")}
              value={query()}
              onValueChange={(event) => query.set(event.value.slice(0, 256))}
            />
          </InputGroup>
        </View>
        <ToggleGroup
          value={[props.sort]}
          onValueChange={({ value }) => {
            if (value[0] === "newest" || value[0] === "oldest") props.onSortChange(value[0]);
          }}
          accessibilityLabel={t("archive.sortNewest")}
          variant="outline"
          size="sm"
        >
          <ToggleGroupItem value="newest">{t("archive.sortNewest")}</ToggleGroupItem>
          <ToggleGroupItem value="oldest">{t("archive.sortOldest")}</ToggleGroupItem>
        </ToggleGroup>
      </View>
      <If when={totalCount() === 0}>
        <View class="gap-1 py-4">
          <Text size="sm" class="font-medium">
            {t("archive.empty")}
          </Text>
          <Text size="sm" tone="muted">
            {t("archive.emptyDetail")}
          </Text>
        </View>
      </If>
      <If when={totalCount() > 0 && filteredGroups().length === 0}>
        <Text size="sm" tone="muted">
          {t("archive.noMatches")}
        </Text>
      </If>
      <Each of={filteredGroups().slice(0, groupLimit())} key={(group) => group.key}>
        {(group) => (
          <AgentAppProjectSection
            title={group().name}
            action={
              <View class="flex-row items-center gap-2">
                <If when={group().projectState === "removed"}>
                  <Badge variant="secondary">{t("archive.projectRemoved")}</Badge>
                </If>
                <If when={group().kind === "project" && !group().removed}>
                  <Button variant="ghost" size="xs" onPress={() => props.onProject(group().path)}>
                    {t("past.openProject")}
                  </Button>
                </If>
              </View>
            }
          >
            <If when={group().kind === "project" && group().path}>
              <Text size="xs" tone="muted" class="truncate">
                {group().path}
              </Text>
            </If>
            <PastList
              entries={group().entries}
              pageSize={GROUP_PAGE_SIZE}
              resetKey={resetKey()}
              busy={props.busy}
              unarchivingIds={props.unarchivingIds}
              onOpen={props.onOpen}
              onUnarchive={props.onUnarchive}
              onFork={props.onFork}
            />
          </AgentAppProjectSection>
        )}
      </Each>
      <If when={filteredGroups().length > groupLimit()}>
        <Button
          variant="ghost"
          size="xs"
          onPress={() => groupLimit.set(groupLimit() + INITIAL_GROUP_LIMIT)}
        >
          {t("past.showMore")}
        </Button>
      </If>
    </AgentAppPage>
  );
}
