import { type CommandOutcome, Failure, type Remote } from "@bowl42/keywire/state";
import { type Agent, type AppCommands, newId, type SentFile } from "@vandra/app";
import type { ReactNode } from "react";
import type { KeptCommands } from "../node/keptCommands.ts";
import { uploader } from "./attachments.ts";
import { CommandSuggestions } from "./CommandSuggestions.tsx";
import type { DraftChoices } from "./draftChoices.ts";
import { MentionHere } from "./MentionLook.tsx";
import { MentionSuggestions } from "./MentionSuggestions.tsx";
import { draftTitle } from "./projects.ts";
import { navigate } from "./route.ts";
import { SessionComposer } from "./SessionComposer.tsx";

export function NewConversationComposer({
  client,
  commands,
  kept,
  agent,
  choices,
  cwd,
  project,
  prepareCwd,
  reason,
  synced,
  node,
  nodeKey,
  onStarted,
  above,
  tools,
}: {
  client: Remote;
  commands: AppCommands;
  // kept, given, keeps the first message: the conversation opens as soon
  // as it is made, the message shown there as sent, or why it was refused.
  kept?: Pick<KeptCommands, "sendMessage">;
  agent: Agent | undefined;
  choices: DraftChoices;
  cwd: string | null;
  project: string | null;
  prepareCwd: () => Promise<string>;
  reason: string;
  synced: boolean;
  node?: string;
  nodeKey: string;
  onStarted?: (project: string | null) => void;
  above?: ReactNode;
  // tools are the conversation's choices, in the box's bar.
  tools?: ReactNode;
}) {
  const terminal = agent?.terminal === true;
  const start = async (text: string, attachments: SentFile[]): Promise<CommandOutcome> => {
    if (reason) return { accepted: false, code: "invalid", message: reason };
    const id = newId();
    const title = draftTitle(text) || draftTitle(attachments.map((a) => a.name).join(", "));
    const { agent: agentId, ...settings } = choices;
    let path: string;
    try {
      path = await prepareCwd();
    } catch (error) {
      return {
        accepted: false,
        code: error instanceof Failure ? error.code : "internal",
        message: error instanceof Error ? error.message : String(error),
      };
    }
    const created = await commands.createSession(
      id,
      title,
      path,
      agentId,
      terminal ? { nativeTerminal: true, terminalPrompt: text } : settings,
    );
    if (!created.accepted) return created;
    if (terminal || kept) {
      const files = attachments.map((a) => ({ name: a.name, at: a.at ?? 0, blob: a.blob }));
      if (!terminal) void kept?.sendMessage(id, text, files, false, false);
      onStarted?.(project);
      navigate({ kind: "conversation", id, ...(node ? { node } : {}) });
      return { accepted: true };
    }
    const sent = await commands.send(id, text, attachments);
    onStarted?.(project);
    navigate({ kind: "conversation", id, ...(node ? { node } : {}) });
    return sent;
  };
  return (
    <MentionHere value={nodeKey}>
      <SessionComposer
        // Each machine's and project's new conversation keeps its draft.
        keep={`${nodeKey}/new/${project ?? ""}`}
        status="ready"
        above={above}
        tools={tools}
        suggestions={
          terminal ? undefined : (
            <>
              <CommandSuggestions commands={agent?.commands ?? []} />
              <MentionSuggestions
                client={client}
                where={cwd !== null ? { cwd } : null}
                node={nodeKey}
              />
            </>
          )
        }
        notice={reason}
        canSend={(text, files) =>
          synced &&
          !reason &&
          (terminal ? text.trim() !== "" && files === 0 : text.trim() !== "" || files > 0)
        }
        onSend={start}
        {...(terminal ? {} : { upload: uploader(commands), uploadScope: nodeKey })}
        inlineFiles={agent?.inlineFiles ?? false}
        voice={client}
      />
    </MentionHere>
  );
}
