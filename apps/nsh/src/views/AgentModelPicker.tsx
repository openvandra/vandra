import type { Agent, Provider } from "@vandra/app";
import { View } from "nsh";
import type { PlanLimits } from "../../../web/src/sessions/planLimits.ts";
import type { ModelMachine, ModelSelection } from "./agentModels.ts";
import { VandraModelPicker } from "./VandraModelPicker.tsx";

export function AgentModelPicker(props: {
  agents: Agent[];
  providers: Provider[];
  limits?: PlanLimits;
  machines?: readonly ModelMachine[];
  nodeResourceId?: string;
  nodeName?: string;
  agent: string;
  choice: ModelSelection;
  onAgentChange: (agent: string) => void;
  /** Said after onAgentChange, where the model is another agent's. */
  onChoiceChange: (choice: ModelSelection) => void;
  onManageProviders?: () => void;
  disabled?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  class?: string;
  /** One "agent · model" chip led by the agent's mark, as web's composer has. */
  combined?: boolean;
}) {
  return (
    <View class="min-w-0">
      <VandraModelPicker
        testID="agent-model-picker"
        class={props.class}
        open={props.open}
        onOpenChange={props.onOpenChange}
        agent={props.agents.find((item) => item.id === props.agent)}
        agents={props.agents}
        providers={props.providers}
        limits={props.limits}
        machines={props.machines}
        nodeResourceId={props.nodeResourceId}
        nodeName={props.nodeName}
        value={props.choice}
        onAgentChange={props.onAgentChange}
        onValueChange={(choice, agent) => {
          if (agent !== props.agent) props.onAgentChange(agent);
          props.onChoiceChange(choice);
        }}
        onManage={props.onManageProviders}
        disabled={props.disabled}
        combined={props.combined}
      />
    </View>
  );
}
