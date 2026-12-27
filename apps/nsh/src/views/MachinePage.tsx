import type {
  Agent,
  AgentInstallations,
  Project,
  Request,
  Session,
  SessionUsage,
} from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Item,
  ItemContent,
  ItemGroup,
  ItemTitle,
} from "agentui/native";
import { type JSX, View } from "nsh";
import { ConnectionMark, type ConnectionState } from "./ConnectionMark.tsx";
import { ConversationRows } from "./ConversationRows.tsx";
import { MachineAgents } from "./MachineAgents.tsx";
import { sharedText, t } from "./messages.ts";
import { NodeIcon } from "./NodeIcon.tsx";

export function MachinePage(props: {
  name: string;
  lending?: JSX.Element;
  joining?: JSX.Element;
  os?: string;
  connection: ConnectionState;
  agents: Agent[];
  installations?: ReadonlyMap<string, AgentInstallations>;
  projects: Project[];
  sessions: Session[];
  requests: Request[];
  usage?: SessionUsage[];
  onProject: (path: string) => void;
  onSession: (id: string) => void;
  onLan?: () => void;
  onHttps?: () => void;
  onPassword?: () => void;
}) {
  return (
    <AgentAppPage
      title={props.name}
      actions={
        <View class="flex-row items-center gap-2">
          <NodeIcon os={props.os} />
          <ConnectionMark state={props.connection} />
        </View>
      }
    >
      <If when={props.onLan || props.onHttps || props.onPassword}>
        <AgentAppProjectSection title={sharedText("providers.services")}>
          <ItemGroup>
            <If when={props.onLan}>
              <Item pressable={!!props.onLan} size="compact" onPress={props.onLan}>
                <ItemContent>
                  <ItemTitle text={sharedText("lan.title")} />
                </ItemContent>
              </Item>
            </If>
            <If when={props.onHttps}>
              <Item pressable={!!props.onHttps} size="compact" onPress={props.onHttps}>
                <ItemContent>
                  <ItemTitle text={sharedText("https.title")} />
                </ItemContent>
              </Item>
            </If>
            <If when={props.onPassword}>
              <Item pressable={!!props.onPassword} size="compact" onPress={props.onPassword}>
                <ItemContent>
                  <ItemTitle text={sharedText("password.title")} />
                </ItemContent>
              </Item>
            </If>
          </ItemGroup>
        </AgentAppProjectSection>
      </If>
      <AgentAppProjectSection title={t("projects.title")}>
        <ItemGroup>
          <Each
            of={props.projects.filter((project) => !project.hidden)}
            key={(project) => project.path}
          >
            {(project) => (
              <Item pressable size="compact" onPress={() => props.onProject(project().path)}>
                <ItemContent>
                  <ItemTitle
                    text={project().path.split(/[\\/]/).filter(Boolean).at(-1) || project().path}
                  />
                </ItemContent>
              </Item>
            )}
          </Each>
        </ItemGroup>
      </AgentAppProjectSection>
      <AgentAppProjectSection title={t("session.conversation")}>
        <ConversationRows
          sessions={props.sessions}
          requests={props.requests}
          usage={props.usage}
          onSelect={props.onSession}
        />
      </AgentAppProjectSection>
      <AgentAppProjectSection title={t("agents.title")}>
        <MachineAgents agents={props.agents} installations={props.installations} />
      </AgentAppProjectSection>
      {props.joining}
      {props.lending}
    </AgentAppPage>
  );
}
