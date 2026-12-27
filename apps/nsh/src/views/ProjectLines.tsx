import {
  ConversationStatusMark,
  DropdownMenu,
  Icon,
  IconButton,
  Item,
  ItemActions,
  ItemContent,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
  statusLabels,
  Text,
} from "agentui/native";
import { effect, type JSX, platform, signal, View } from "nsh";
import type { NodeHomeIndex } from "../client/node-home.ts";
import { relative } from "../shared/relativeTime.ts";
import type { HomeProject } from "./homeProjects.ts";
import { sharedText } from "./messages.ts";

// ProjectLines are a machine's projects as web's machine page lists them:
// the name and its path, then branch, cost and when it was last active in
// columns, its most pressing status and its menu.
export function ProjectLines(props: {
  projects: readonly HomeProject[];
  branches: ReadonlyMap<string, string>;
  now: number;
  onSelect: (path: string) => void;
  menu: (project: HomeProject) => JSX.Element;
}) {
  const phone = platform.idiom === "phone";
  return (
    <ItemGroup size="compact" columns={phone ? undefined : 4}>
      <Each of={props.projects} key={(project) => project.path}>
        {(project) => (
          <Item
            pressable
            size="compact"
            testID={`machine-project:${project().path}`}
            label={project().name}
            onPress={() => props.onSelect(project().path)}
            actions={
              <ItemActions>
                <If when={project().status}>
                  <ConversationStatusMark
                    status={project().status}
                    label={statusLabels[project().status!]}
                  />
                </If>
                <DropdownMenu
                  side="bottom"
                  align="end"
                  trigger={
                    <IconButton
                      icon="MoreHorizontal"
                      size="sm"
                      label={sharedText("projects.menu").replace("{name}", project().name)}
                    />
                  }
                >
                  {props.menu(project())}
                </DropdownMenu>
              </ItemActions>
            }
          >
            <ItemMedia variant="icon">
              <Icon name="Folder01" tone="muted" />
            </ItemMedia>
            <ItemContent>
              <View class="flex-row min-w-0 items-baseline gap-2">
                <ItemTitle text={project().name} />
                <If when={!phone}>
                  <Text size="xs" tone="muted" class="min-w-0 shrink line-clamp-1">
                    {project().path}
                  </Text>
                </If>
              </View>
            </ItemContent>
            <If when={!phone}>
              {/* The branch glyph keeps its room on every row, so that the column lines up. */}
              <View class="shrink-0 flex-row items-center gap-1">
                <View class="size-3">
                  <If when={props.branches.get(project().path)}>
                    <Icon name="GitBranch" size="xs" tone="muted" />
                  </If>
                </View>
                <ItemMeta align="start">{props.branches.get(project().path) ?? ""}</ItemMeta>
              </View>
              <ItemMeta hideBelow="lg">{project().cost}</ItemMeta>
              <ItemMeta>
                {project().active > 0 ? relative(project().active, props.now) : ""}
              </ItemMeta>
            </If>
          </Item>
        )}
      </Each>
    </ItemGroup>
  );
}

function IndexedProjectLine(props: {
  path: string;
  index: NodeHomeIndex;
  branches: () => ReadonlyMap<string, string>;
  now: number;
  onSelect: (path: string) => void;
  menu: (project: HomeProject) => JSX.Element;
}) {
  const initial = props.index.project(props.path);
  if (!initial) return null;
  const phone = platform.idiom === "phone";
  const project = signal<HomeProject>(initial);
  effect(() =>
    props.index.watchProject(
      props.path,
      (next) => {
        if (next) project.set(next);
      },
      true,
    ),
  );
  return (
    <Item
      pressable
      size="compact"
      testID={`machine-project:${props.path}`}
      label={project().name}
      onPress={() => props.onSelect(props.path)}
      actions={
        <ItemActions>
          <If when={Boolean(project().status)}>
            <ConversationStatusMark
              status={project().status}
              label={statusLabels[project().status!]}
            />
          </If>
          <DropdownMenu
            side="bottom"
            align="end"
            trigger={
              <IconButton
                icon="MoreHorizontal"
                size="sm"
                label={sharedText("projects.menu").replace("{name}", project().name)}
              />
            }
          >
            {props.menu(project())}
          </DropdownMenu>
        </ItemActions>
      }
    >
      <ItemMedia variant="icon">
        <Icon name="Folder01" tone="muted" />
      </ItemMedia>
      <ItemContent>
        <View class="flex-row min-w-0 items-baseline gap-2">
          <ItemTitle text={project().name} />
          <If when={!phone}>
            <Text size="xs" tone="muted" class="min-w-0 shrink line-clamp-1">
              {props.path}
            </Text>
          </If>
        </View>
      </ItemContent>
      <If when={!phone}>
        <View class="shrink-0 flex-row items-center gap-1">
          <View class="size-3">
            <If when={Boolean(props.branches().get(props.path))}>
              <Icon name="GitBranch" size="xs" tone="muted" />
            </If>
          </View>
          <ItemMeta align="start">{props.branches().get(props.path) ?? ""}</ItemMeta>
        </View>
        <ItemMeta hideBelow="lg">{project().cost}</ItemMeta>
        <ItemMeta>{project().active > 0 ? relative(project().active, props.now) : ""}</ItemMeta>
      </If>
    </Item>
  );
}

/**
 * Fine-grained project list: renders by stable path array and subscribes each
 * row solely to its own NodeHomeIndex project channel.
 */
export function IndexedProjectLines(props: {
  paths: readonly string[];
  index: NodeHomeIndex;
  nodeKey: string;
  branches: ReadonlyMap<string, string>;
  now: number;
  onSelect: (path: string) => void;
  menu: (project: HomeProject) => JSX.Element;
}) {
  const phone = platform.idiom === "phone";
  return (
    <ItemGroup size="compact" columns={phone ? undefined : 4}>
      <Each of={props.paths} key={(path) => `${props.nodeKey}:${path}`}>
        {(path) => (
          <IndexedProjectLine
            path={path()}
            index={props.index}
            branches={() => props.branches}
            now={props.now}
            onSelect={props.onSelect}
            menu={props.menu}
          />
        )}
      </Each>
    </ItemGroup>
  );
}
