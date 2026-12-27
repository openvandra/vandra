import { type Agent, type AgentInstallations, AgentState } from "@vandra/app";
import {
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMeta,
  ItemTitle,
  StatusMark,
  Text,
} from "agentui/native";
import { t } from "./messages.ts";

export function MachineAgents(props: {
  agents: Agent[];
  installations?: ReadonlyMap<string, AgentInstallations>;
}) {
  return (
    <ItemGroup label={t("agents.title")}>
      <Each of={props.agents} key={(agent) => agent.id}>
        {(agent) => (
          <Item size="compact">
            <ItemContent>
              <ItemTitle text={agent().name || agent().id} />
              <If when={agent().account?.label || agent().account?.email}>
                <ItemDescription>
                  {[agent().account?.label, agent().account?.email].filter(Boolean).join(" · ")}
                </ItemDescription>
              </If>
              <If
                when={props.installations
                  ?.get(agent().id)
                  ?.candidates.find((candidate) => candidate.id === agent().installation)}
              >
                <ItemDescription>
                  {
                    props.installations
                      ?.get(agent().id)
                      ?.candidates.find((candidate) => candidate.id === agent().installation)?.path
                  }
                </ItemDescription>
              </If>
              <If when={agent().problem}>
                <ItemDescription>{agent().problem}</ItemDescription>
              </If>
            </ItemContent>
            <ItemMeta>
              <Text size="xs" tone="muted">
                {agent().version}
              </Text>
            </ItemMeta>
            <StatusMark
              tone={
                agent().state === AgentState.READY
                  ? "success"
                  : agent().state === AgentState.FAILED
                    ? "destructive"
                    : "neutral"
              }
              label={
                agent().state === AgentState.READY
                  ? t("agents.ready")
                  : agent().state === AgentState.FAILED
                    ? t("agents.failed")
                    : agent().state === AgentState.SIGNED_OUT
                      ? t("agents.signedOut")
                      : t("agents.unknown")
              }
            />
          </Item>
        )}
      </Each>
    </ItemGroup>
  );
}
