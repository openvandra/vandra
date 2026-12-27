import { create } from "@bufbuild/protobuf";
import { type Agent, AgentSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { mount, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { AgentModelPicker } from "./src/views/AgentModelPicker.tsx";

const agents = ["one", "two"].map((id) => create(AgentSchema, { id, name: id }));

mount(() => {
  const known = signal<Agent[]>([]);
  const agent = signal("one");
  return (
    <Window id="lead-mark" title="Lead mark">
      <View class="flex-1 bg-background">
        <Button testID="arrive" onPress={() => known.set(agents)}>
          Arrive
        </Button>
        <Button testID="switch" onPress={() => agent.set("two")}>
          Switch
        </Button>
        <Button testID="leave" onPress={() => known.set([])}>
          Leave
        </Button>
        <AgentModelPicker
          agents={known()}
          providers={[]}
          agent={agent()}
          choice={{ provider: "", model: "", effort: "" }}
          onAgentChange={agent.set}
          onChoiceChange={() => {}}
          combined
        />
      </View>
    </Window>
  );
});
