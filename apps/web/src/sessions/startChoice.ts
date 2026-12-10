import type { Agent, Provider, StartChoice } from "@vandra/app";
import { defaultPermission } from "./draftChoices.ts";

// fitChoice keeps a start's choice to what its Node offers, as the user
// moves it to another Node or agent: the agent if the Node has it, else
// its first; the provider if the Node has it, else the agent's own
// sign-in, with no model; the level if the agent has it, else its default.
export function fitChoice(
  choice: StartChoice,
  agents: readonly Agent[],
  providers: readonly Provider[],
): StartChoice {
  const agent = agents.find((a) => a.id === choice.agent) ?? agents[0];
  if (!agent) return choice;
  const next = { ...choice, agent: agent.id };
  if (next.provider !== "" && !providers.some((p) => p.id === next.provider)) {
    next.provider = "";
    next.model = "";
    next.effort = "";
  }
  if (!agent.permissions.some((l) => l.id === next.permission))
    next.permission = defaultPermission(agent);
  return next;
}

// sentPrompt is what a start's answer says the new session is sent:
// nothing where the user left the agent's prompt as it was, which the
// Node then sends whole.
export const sentPrompt = (edited: string, asked: string) =>
  edited.trim() === "" || edited === asked ? "" : edited;
