import type { Agent, Provider } from "@vandra/app";
import { t } from "../shared/messages.ts";
import type { ModelChoice } from "./ModelPicker.tsx";
import { modelsWith } from "./providers.ts";

// choiceLabel names a choice as the button shows it: "Opus · High", or
// "Relay · Opus" with a provider.
export function choiceLabel(agent: Agent, providers: Provider[], choice: ModelChoice): string {
  const provider = providers.find((p) => p.id === choice.provider);
  const model = modelsWith(agent, provider).find((m) => m.id === choice.model);
  const name =
    model?.id === "" && model.standsFor
      ? `${t("model.default")} · ${model.standsFor}`
      : model?.name || choice.model || t("model.default");
  const effort = model?.efforts.find((e) => e.id === choice.effort);
  const label = effort ? `${name} · ${effort.name || effort.id}` : name;
  return choice.provider ? `${provider?.name || t("model.unknownProvider")} · ${label}` : label;
}
