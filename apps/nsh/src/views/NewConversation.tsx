import {
  AgentAppStart,
  type AppProject,
  type ModelGroup,
  ModelPicker,
  ProjectPicker,
  Text,
} from "agentui/native";
import { type JSX, platform, View } from "nsh";
import { MachinePicker } from "./MachinePicker.tsx";
import { sharedText, t } from "./messages.ts";
import type { NetworkMachine } from "./NetworkPage.tsx";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export type AgentChoice = { id: string; label: string; disabled?: boolean };
export function NewConversation(props: {
  machines?: NetworkMachine[];
  machine?: string | null;
  onMachineChange?: (id: string) => void;
  agents: AgentChoice[];
  agent: string | null;
  onAgentChange: (id: string) => void;
  models: ModelGroup[];
  model: string | null;
  onModelChange: (id: string) => void;
  effort?: string;
  onEffortChange?: (effort: string) => void;
  projects: AppProject[];
  project: string | null;
  onProjectChange: (id: string | null) => void;
  disabled?: boolean;
  children?: JSX.Element;
}) {
  const machine = () => props.machines?.find((item) => item.id === props.machine);
  return (
    <AgentAppStart title={t("draft.title")}>
      <View class="flex-row flex-wrap gap-2">
        <If when={(props.machines?.length ?? 0) > 1 && props.onMachineChange}>
          <MachinePicker
            machines={props.machines ?? []}
            value={props.machine ?? null}
            onValueChange={(id) => props.onMachineChange?.(id)}
            disabled={props.disabled}
          />
        </If>
        <WorkspaceChoice
          title={t("draft.agent")}
          header={
            platform.idiom !== "desktop" && machine() ? (
              <Text size="xs" tone="muted">
                {sharedText("model.installedOn").replace("{machine}", machine()!.name)}
              </Text>
            ) : undefined
          }
          items={props.agents.map((agent) => ({
            value: agent.id,
            label: agent.label,
            disabled: agent.disabled,
          }))}
          value={props.agent}
          onValueChange={props.onAgentChange}
          disabled={props.disabled}
        />
        <ModelPicker
          groups={props.models}
          value={props.model}
          onValueChange={({ id }) => props.onModelChange(id)}
          effort={props.effort}
          choosesEffort={!!props.onEffortChange}
          onEffortChange={({ effort }) => props.onEffortChange?.(effort)}
          showGroup
          disabled={props.disabled}
        />
        <ProjectPicker
          projects={props.projects}
          value={props.project}
          onValueChange={({ project }) => props.onProjectChange(project)}
          disabled={props.disabled}
        />
      </View>
      <View class="w-full">{props.children}</View>
    </AgentAppStart>
  );
}
