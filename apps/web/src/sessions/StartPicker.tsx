import { AgentState } from "@vandra/app";
import { createContext, useContext } from "react";
import type { ComposerMention } from "@/components/composer";
import { t } from "../shared/messages.ts";
import { MentionHere } from "./MentionLook.tsx";
import { ModelPicker, noChoice } from "./ModelPicker.tsx";
import { networkLimits } from "./planLimits.ts";
import { modelsWith } from "./providers.ts";
import { startTag } from "./refMentions.ts";
import { projectOf } from "./startSuggestions.ts";
import { BridgeNodes } from "./useBridging.ts";

// StartOpener opens, from a message's mentions, the picker of a new
// conversation to start in cwd; none where there is no picker.
export const StartOpener = createContext<((cwd: string) => void) | undefined>(undefined);

// StartPicker picks a new conversation's agent and model as the model
// picker picks a conversation's, on the Node a message is written on, and
// gives it as a mention. Its button is out of sight: "@" opens it.
export function StartPicker({
  cwd,
  open,
  onOpenChange,
  onPick,
}: {
  cwd: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onPick: (mention: ComposerMention) => void;
}) {
  const { nodes, models, network } = useContext(BridgeNodes);
  const key = useContext(MentionHere);
  const entry = nodes.find((n) => n.entry.key === key)?.entry;
  const hex = entry?.node;
  const model = key === undefined ? undefined : models.get(key);
  const agents =
    model?.agents.filter(
      (a) => !a.newWorkDisabled && !a.terminal && a.state !== AgentState.FAILED,
    ) ?? [];
  if (!hex || !model || !network || agents.length === 0) return null;
  return (
    // Its button is no control of the page's: "@" opens it.
    <span className="sr-only" aria-hidden inert>
      <ModelPicker
        node={key}
        agent={agents[0]}
        agents={agents}
        providers={model.providers}
        limits={networkLimits(
          model.limits,
          [...models].flatMap(([k, m]) => (k === key ? [] : [m.limits])),
        )}
        value={noChoice}
        open={open}
        onOpenChange={onOpenChange}
        onValueChange={(choice, id) => {
          // A thinking step changed with no model picked yet.
          if (choice.provider === noChoice.provider) return;
          const agent = agents.find((a) => a.id === id);
          const provider = model.providers.find((p) => p.id === choice.provider);
          const m = agent && modelsWith(agent, provider).find((m) => m.id === choice.model);
          onOpenChange(false);
          onPick({
            type: "mention",
            trigger: "@",
            id: startTag(network, {
              node: hex,
              agent: id,
              ...choice,
              cwd,
              names: {
                provider: provider?.name,
                project: projectOf(cwd, model.projects),
                machine: entry.name,
              },
            }),
            label: m?.id === "" ? m.standsFor || t("model.default") : m?.name || choice.model,
          });
        }}
      />
    </span>
  );
}
