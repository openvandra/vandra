import { create } from "@bufbuild/protobuf";
import { type Agent, type Command, CommandSchema, type SessionCommands } from "@vandra/app";
import type { ComposerSuggestion } from "@/components/composer";
import { t } from "../shared/messages.ts";

// commandsFor is what a session offers: its entry in AGENT_COMMANDS, even an
// empty one, replaces its agent's commands. One the Node compacts lists
// "compact" too, which the Node takes itself when its agent lists none.
export function commandsFor(
  agent: Agent | undefined,
  session: SessionCommands | undefined,
  compacts = false,
): Command[] {
  const list = session?.commands ?? agent?.commands ?? [];
  if (!compacts || list.some((c) => c.name === "compact")) return list;
  const label = agent?.name || agent?.id;
  const supportsInstructions = agent?.compactInstructions === true;
  return [
    create(CommandSchema, {
      name: "compact",
      description: supportsInstructions
        ? t("queue.compact")
        : label
          ? t("compact.noInstructions", { agent: label })
          : t("compact.noInstructionsGeneric"),
      argumentHint: supportsInstructions ? t("compact.instructionsHint") : "",
    }),
    ...list,
  ];
}

// commandSuggestions are the commands whose names hold query, those that
// start with it first; at most 50, with total when there are more.
export function commandSuggestions(commands: Command[], query: string) {
  const needle = query.toLowerCase();
  const prefix: ComposerSuggestion[] = [];
  const containing: ComposerSuggestion[] = [];
  for (const command of commands) {
    const name = command.name.toLowerCase();
    const index = name.indexOf(needle);
    if (index < 0) continue;
    const start = Array.from(name.slice(0, index)).length;
    const item: ComposerSuggestion = {
      id: command.name,
      label: command.name,
      ...(command.description ? { description: command.description } : {}),
      ...(command.argumentHint ? { detail: command.argumentHint } : {}),
      highlight: Array.from(needle, (_, i) => start + i),
    };
    (index === 0 ? prefix : containing).push(item);
  }
  const matches = [...prefix, ...containing];
  return {
    items: matches.slice(0, 50),
    ...(matches.length > 50 ? { total: matches.length } : {}),
  };
}

// isCommand says whether a sent message is only a command and its
// arguments ("/compact", "/review 12"), an order to the agent's app rather
// than words to its model. A path ("/tmp/x") is not one.
export const isCommand = (text: string) => /^\/[a-z][a-z0-9_:-]*(?:[ \t][^\n]*)?$/.test(text);
