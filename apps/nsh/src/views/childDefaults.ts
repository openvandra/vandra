import type { ChildDefaults, ChildDefaultsInit } from "@vandra/app";
import type { ModelSelection } from "./agentModels.ts";

type Draft = {
  agent: string;
  agents: { agent: string; model?: { provider: string; model: string }; effort: string }[];
};
function copy(held?: ChildDefaults): Draft {
  return {
    agent: held?.agent ?? "",
    agents: (held?.agents ?? []).map((row) => ({
      agent: row.agent,
      ...(row.model ? { model: { provider: row.model.provider, model: row.model.model } } : {}),
      effort: row.effort,
    })),
  };
}
export function withDefaultAgent(
  held: ChildDefaults | undefined,
  agent: string,
): ChildDefaultsInit {
  return { ...copy(held), agent };
}
export function withAgentModel(
  held: ChildDefaults | undefined,
  agent: string,
  choice: ModelSelection | undefined,
): ChildDefaultsInit {
  const next = copy(held);
  const previous = next.agents?.find((row) => row.agent === agent);
  const effort = choice?.effort ?? previous?.effort ?? "";
  const rows = (next.agents ?? []).filter((row) => row.agent !== agent);
  if (choice || effort)
    rows.push({
      agent,
      ...(choice ? { model: { provider: choice.provider, model: choice.model } } : {}),
      effort,
    });
  return { ...next, agents: rows.sort((a, b) => (a.agent ?? "").localeCompare(b.agent ?? "")) };
}
export function withAgentEffort(
  held: ChildDefaults | undefined,
  agent: string,
  effort: string,
): ChildDefaultsInit {
  const next = copy(held);
  const row = next.agents?.find((item) => item.agent === agent);
  const rows = (next.agents ?? []).filter((item) => item.agent !== agent);
  if (row?.model || effort)
    rows.push({ agent, ...(row?.model ? { model: row.model } : {}), effort });
  return { ...next, agents: rows.sort((a, b) => (a.agent ?? "").localeCompare(b.agent ?? "")) };
}
export function withoutAgentDefault(
  held: ChildDefaults | undefined,
  agent: string,
): ChildDefaultsInit {
  const next = copy(held);
  return { ...next, agents: next.agents.filter((row) => row.agent !== agent) };
}
