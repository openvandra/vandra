import type { Agent, Provider } from "@vandra/app";
import { t } from "../shared/messages.ts";
import type { ModelChoice } from "./ModelPicker.tsx";
import { modelsForChoice } from "./providers.ts";

// choiceLabel names a choice as the button shows it: "Opus · High", or
// "Relay · Opus" with a provider.
export function choiceLabel(agent: Agent, providers: Provider[], choice: ModelChoice): string {
  const provider = choice.provider ? providers.find((p) => p.id === choice.provider) : undefined;
  const model = modelsForChoice(agent, providers, choice.provider).find(
    (m) => m.id === choice.model,
  );
  // Keep a known model's display name for a removed provider without borrowing
  // its own configuration's efforts or default mapping.
  const fallbackName =
    !model && choice.provider && !provider && choice.model
      ? agent.models.find((m) => m.id === choice.model)?.name
      : undefined;
  const name =
    model?.id === "" && model.standsFor
      ? `${t("model.default")} · ${model.standsFor}`
      : model?.name || fallbackName || choice.model || t("model.default");
  const effort = model?.efforts.find((e) => e.id === choice.effort);
  const label = effort ? `${name} · ${effort.name || effort.id}` : name;
  return choice.provider ? `${provider?.name || t("model.unknownProvider")} · ${label}` : label;
}
