import type { PastSession, Project, Request, Session, SessionUsage } from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Button,
  Fact,
  FactList,
  Field,
  Input,
  Text,
} from "agentui/native";
import { computed, type JSX, signal, View } from "nsh";
import { filterPast } from "../client/archived-sessions.ts";
import { reuse } from "../client/reuse.ts";
import { ConversationRows } from "./ConversationRows.tsx";
import { sharedText, t } from "./messages.ts";
import { type PageMention, PageMentions, type PageMentionsAnswer } from "./PageMentions.tsx";
import { PastList } from "./PastList.tsx";

export type ProjectMention = PageMention;

export function ProjectPage(props: {
  project: Project;
  synced: boolean;
  sessions: Session[];
  requests: Request[];
  usage?: SessionUsage[];
  past?: PastSession[];
  branch?: string;
  machine?: string;
  spent?: string;
  defaults?: JSX.Element;
  composer?: JSX.Element;
  onSession: (id: string) => void;
  onPast?: (session: PastSession) => void;
  onUnarchivePast?: (session: PastSession) => void;
  onForkPast?: (session: PastSession) => void;
  pastBusy?: boolean;
  unarchivingIds?: ReadonlySet<string>;
  mentions?: PageMentionsAnswer;
  onSearch?: (query: string) => void;
  onOpenMention?: (mention: ProjectMention) => void;
  onRemove?: (path: string) => void;
}) {
  const search = signal("");
  const query = computed(() => search().trim().toLocaleLowerCase());
  const match = (title: string) => !query() || title.toLocaleLowerCase().includes(query());
  // Each is read in several places, of lists with thousands of entries.
  const path = computed(() => props.project.path);
  const sessions = computed((previous: Session[] | undefined) =>
    reuse(
      previous,
      props.sessions.filter(
        (s) => !s.unlisted && !s.home && !s.scratch && (s.checkout || s.cwd) === path(),
      ),
    ),
  );
  const past = computed((previous: PastSession[] | undefined) =>
    reuse(
      previous,
      (props.past ?? []).filter((p) => !p.home && !p.gone && (p.checkout || p.cwd) === path()),
    ),
  );
  const foundSessions = computed(() =>
    sessions().filter((s) => match(s.title || t("session.untitled"))),
  );
  const foundPast = computed(() => filterPast(past(), query(), t("session.untitled")));
  const name = () => props.project.path.split(/[\\/]/).filter(Boolean).at(-1) || props.project.path;
  const folder = () =>
    props.project.path.slice(0, Math.max(props.project.path.search(/[\\/][^\\/]*$/), 0)) ||
    props.project.path;
  return (
    <AgentAppPage
      title={name()}
      actions={
        <If when={props.onRemove}>
          <Button variant="outline" onPress={() => props.onRemove?.(props.project.path)}>
            {sharedText("project.remove")}
          </Button>
        </If>
      }
    >
      <FactList>
        <Fact label={sharedText("project.folder")} class="max-w-64">
          {folder()}
        </Fact>
        <If when={props.branch}>
          <Fact label={sharedText("project.branch")}>{props.branch ?? ""}</Fact>
        </If>
        <If when={props.machine}>
          <Fact label={sharedText("project.machine")}>{props.machine ?? ""}</Fact>
        </If>
        <If when={props.spent}>
          <Fact label={sharedText("project.spentLabel")}>{props.spent ?? ""}</Fact>
        </If>
        <If when={props.synced}>
          <Fact label={sharedText("project.count")}>
            {String(sessions().length + past().length)}
          </Fact>
        </If>
        <If when={props.defaults}>
          <Field class="gap-0">
            <Text size="xs" tone="muted">
              {t("childDefaults.title")}
            </Text>
            {props.defaults}
          </Field>
        </If>
      </FactList>
      <View class="gap-4">
        <Input
          testID="project-search"
          value={search()}
          onValueChange={(event) => {
            const value = event.value.slice(0, 256);
            search.set(value);
            props.onSearch?.(value);
          }}
          placeholder={sharedText("search.placeholder")}
        />
        <If when={sessions().length > 0}>
          <ConversationRows
            sessions={foundSessions()}
            requests={props.requests}
            usage={props.usage}
            onSelect={props.onSession}
          />
        </If>
        <If when={props.synced && sessions().length === 0 && past().length === 0}>
          <Text tone="muted">{sharedText("project.empty")}</Text>
        </If>
        <If when={foundPast().length > 0}>
          <AgentAppProjectSection title={sharedText("past.title")}>
            <PastList
              entries={foundPast()}
              resetKey={query()}
              busy={props.pastBusy}
              unarchivingIds={props.unarchivingIds}
              onOpen={props.onPast}
              onUnarchive={props.onUnarchivePast}
              onFork={props.onForkPast}
            />
          </AgentAppProjectSection>
        </If>
        <PageMentions
          query={search()}
          mentions={props.mentions}
          titles={foundSessions().length + foundPast().length}
          onOpen={props.onOpenMention}
        />
        {props.composer}
      </View>
    </AgentAppPage>
  );
}
