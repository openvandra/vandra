import type { Engine } from "@vandra/app";
import { sharedText } from "./messages.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export type BridgeSource = { node: string; engine: string; engineProvider: string; name: string };
export type BridgeMachine = { id: string; name: string; engines: readonly Engine[] };
/** Machine id is the Node resource ID, not its transport key. */
export function BridgeSourcePicker(props: {
  machines: readonly BridgeMachine[];
  value?: BridgeSource;
  disabled?: boolean;
  onChange: (source: BridgeSource) => void;
}) {
  const sources = () =>
    props.machines.flatMap((machine) =>
      machine.engines.flatMap((engine) => [
        ...(engine.models.length
          ? [
              {
                node: machine.id,
                engine: engine.agent,
                engineProvider: "",
                name: `${machine.name} · ${engine.name || engine.agent}`,
              },
            ]
          : []),
        ...engine.providers.map((provider) => ({
          node: machine.id,
          engine: engine.agent,
          engineProvider: provider.id,
          name: `${machine.name} · ${engine.name || engine.agent} · ${provider.name || provider.id}`,
        })),
      ]),
    );
  const key = (source: BridgeSource) =>
    JSON.stringify([source.node, source.engine, source.engineProvider]);
  return (
    <WorkspaceChoice
      testID="bridge-source"
      title={sharedText("providers.title")}
      value={props.value ? key(props.value) : ""}
      disabled={props.disabled}
      items={sources().map((source) => ({ value: key(source), label: source.name }))}
      onValueChange={(value) => {
        const selected = sources().find((source) => key(source) === value);
        if (selected) props.onChange(selected);
      }}
    />
  );
}
