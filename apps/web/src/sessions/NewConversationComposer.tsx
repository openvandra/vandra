import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { type Agent, type AppCommands, newId, type SentFile } from "@vandra/app";
import type { ReactNode } from "react";
import { uploader } from "./attachments.ts";
import { CommandSuggestions } from "./CommandSuggestions.tsx";
import type { DraftChoices } from "./draftChoices.ts";
import { MentionHere } from "./MentionLook.tsx";
import { MentionSuggestions } from "./MentionSuggestions.tsx";
import { navigate } from "./route.ts";
import { SessionComposer } from "./SessionComposer.tsx";
import { startConversation } from "./startConversation.ts";

export function NewConversationComposer({
  client,
  commands,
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
  agent: Agent | undefined;
  choices: DraftChoices;
  cwd: string | null;
  project: string | null;
  prepareCwd: () => Promise<string>;
  reason: string;
  synced: boolean;
  node?: string;
  nodeKey: string;
  // onStarted is told of a conversation started, before it is shown.
  onStarted?: (project: string | null, id: string) => void;
  above?: ReactNode;
  // tools are the conversation's choices, in the box's bar.
  tools?: ReactNode;
}) {
  const terminal = agent?.terminal === true;
  const start = async (text: string, files: SentFile[]): Promise<CommandOutcome> => {
    if (reason) return { accepted: false, code: "invalid", message: reason };
    const id = newId();
    const out = await startConversation({
      commands,
      prepareCwd,
      id,
      choices,
      terminal,
      text,
      files,
    });
    if (out.accepted) {
      onStarted?.(project, id);
      navigate({ kind: "conversation", id, ...(node ? { node } : {}) });
    }
    return out;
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
