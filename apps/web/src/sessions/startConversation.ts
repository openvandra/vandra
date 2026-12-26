import { type CommandOutcome, Failure, Stopped, Uncertain } from "@openvandra/keywire/state";
import type { AppCommands, SentFile } from "@vandra/app";
import type { DraftChoices } from "./draftChoices.ts";
import { draftTitle } from "./projects.ts";

// uncertainCode is the outcome of a start the Node may or may not have
// made: the answer was lost, so the conversation may exist.
export const uncertainCode = "uncertain";

// startConversation starts conversation id with its first message in one
// command, so that a page gone before the answer leaves the conversation
// with its message or neither. A native terminal takes the text as its
// own prompt. It never throws: a lost answer is uncertain, not refused.
export async function startConversation({
  commands,
  prepareCwd,
  id,
  choices,
  terminal,
  text,
  files,
}: {
  commands: Pick<AppCommands, "createSession">;
  prepareCwd: () => Promise<string>;
  id: string;
  choices: DraftChoices;
  terminal: boolean;
  text: string;
  files: SentFile[];
}): Promise<CommandOutcome> {
  const title = draftTitle(text) || draftTitle(files.map((f) => f.name).join(", "));
  const { agent, ...settings } = choices;
  let cwd: string;
  try {
    cwd = await prepareCwd();
  } catch (error) {
    return refused(error);
  }
  try {
    if (terminal)
      return await commands.createSession(id, title, cwd, agent, {
        nativeTerminal: true,
        terminalPrompt: text,
      });
    return await commands.createSession(
      id,
      title,
      cwd,
      agent,
      { ...settings, prompt: text },
      files,
    );
  } catch (error) {
    return startError(error);
  }
}

function startError(error: unknown): CommandOutcome {
  if (error instanceof Uncertain || error instanceof Stopped)
    return { accepted: false, code: uncertainCode, message: error.message };
  return refused(error);
}

function refused(error: unknown): CommandOutcome {
  return {
    accepted: false,
    code: error instanceof Failure ? error.code : "internal",
    message: error instanceof Error ? error.message : String(error),
  };
}

// One dialog represents one run. A lost answer must not give a retry a
// second session id, or make another checkout of the selected branch.
export function flowRun(id: string) {
  let path: string | undefined;
  return {
    id,
    async start(
      commands: Pick<AppCommands, "startFlow">,
      prepareCwd: () => Promise<string>,
      choices: DraftChoices,
      prompts: string[],
      pauseBefore: number[],
    ): Promise<CommandOutcome> {
      try {
        path ??= await prepareCwd();
      } catch (error) {
        return refused(error);
      }
      try {
        return await commands.startFlow(
          id,
          draftTitle(prompts[0]!),
          path,
          prompts,
          choices,
          pauseBefore,
        );
      } catch (error) {
        return startError(error);
      }
    },
  };
}
