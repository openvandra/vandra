import { Text } from "agentui/native";
import { View } from "nsh";
import { NodeIcon } from "./NodeIcon.tsx";
export function NodeLabel(props: { name: string; os?: string }) {
  return (
    <View class="flex-row items-center gap-2">
      <NodeIcon os={props.os} />
      <Text tone="muted">{props.name}</Text>
    </View>
  );
}
