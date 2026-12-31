import { agentUri, formatRef } from "@vandra/app";
import type { ComposerMention } from "agentui/native";
import { FieldDialog } from "agentui/native";
import { signal } from "nsh";
import type { Snapshot } from "./client/client.ts";
import { AgentModelPicker } from "./views/AgentModelPicker.tsx";
import {
  catalogModelName,
  draftSelectableAgents,
  type ModelSelection,
} from "./views/agentModels.ts";

export function StartMention(props: {
  state: Snapshot;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onPick: (mention: ComposerMention) => void;
}) {
  const pickedAgent = signal("");
  const selectable = () => draftSelectableAgents(props.state.agents);
  const agent = () => pickedAgent() || selectable()[0]?.id || "";
  const choice = signal<ModelSelection>({ provider: "", model: "", effort: "" });
  const session = () => props.state.sessions.find((item) => item.id === props.state.selected);
  return (
    <FieldDialog
      open={props.open}
      onOpenChange={({ open }) => props.onOpenChange(open)}
      title="New conversation mention"
      labels={{ save: "Insert mention", cancel: "Cancel" }}
      canSave={
        props.state.connected &&
        !!props.state.networkId &&
        !!props.state.nodeResourceId &&
        selectable().some((item) => item.id === agent())
      }
      onSave={() => {
        const selected = choice();
        const offered = props.state.agents.find((item) => item.id === agent());
        const provider = props.state.providers.find((item) => item.id === selected.provider);
        props.onPick({
          trigger: "@",
          label: selected.model
            ? catalogModelName(offered, selected.model, provider, selected.provider)
            : "Default",
          id: formatRef("start", {
            uri: agentUri(
              Uint8Array.from(props.state.networkId.match(/../g) ?? [], (byte) =>
                Number.parseInt(byte, 16),
              ),
              props.state.nodeResourceId,
              agent(),
            ),
            provider: selected.provider || "own",
            model: selected.model,
            effort: selected.effort,
            cwd: session()?.cwd ?? "",
            node: props.state.nodeName,
            "provider-name": props.state.providers.find((item) => item.id === selected.provider)
              ?.name,
          }),
        });
        props.onOpenChange(false);
      }}
    >
      <If when={props.open}>
        <AgentModelPicker
          agents={selectable()}
          providers={props.state.providers}
          limits={props.state.limits}
          machines={props.state.machines}
          nodeResourceId={props.state.nodeResourceId}
          nodeName={props.state.nodeName}
          agent={agent()}
          choice={choice()}
          onAgentChange={(id) => {
            pickedAgent.set(id);
            choice.set({ provider: "", model: "", effort: "" });
          }}
          onChoiceChange={choice.set}
        />
      </If>
    </FieldDialog>
  );
}
