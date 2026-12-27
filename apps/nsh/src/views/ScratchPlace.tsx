import { Button } from "agentui/native";
import { sharedText } from "./messages.ts";

export function ScratchPlace(props: { path?: string; onChoose?: (path: string) => void }) {
  return (
    <If when={props.path}>
      <Button
        variant="ghost"
        size="sm"
        accessibilityLabel={sharedText("scratch.label").replace("{path}", props.path ?? "")}
        disabled={!props.onChoose}
        onPress={() => props.onChoose?.(props.path ?? "")}
      >
        {props.path?.split(/[\\/]/).filter(Boolean).at(-1) || props.path || ""}
      </Button>
    </If>
  );
}
