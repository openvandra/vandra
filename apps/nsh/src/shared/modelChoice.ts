import type { Model } from "@vandra/app";

export type ModelChoice = {
  provider: string;
  model: string;
  effort: string;
};

export type ModelChange = ModelChoice | Pick<ModelChoice, "effort">;

// effortFor keeps effort for model if it has it, else its default.
export function effortFor(model: Model | undefined, effort: string): string {
  return model?.efforts.some((e) => e.id === effort) ? effort : "";
}

// An empty choice leaves effort to the agent. If it names no default,
// the first advertised level must still be a separate, selectable step.
export function effortSteps(model: Model, defaultLabel: string) {
  if (!model.efforts.length) return {};
  const efforts = model.efforts.map((e) => ({ value: e.id, label: e.name || e.id }));
  if (efforts.some((e) => e.value === model.defaultEffort)) {
    return { efforts, defaultEffort: model.defaultEffort };
  }
  efforts.unshift({ value: "", label: defaultLabel });
  return { efforts, defaultEffort: "" };
}
