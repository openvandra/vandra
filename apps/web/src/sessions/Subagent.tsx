import type { Remote } from "@openvandra/keywire/state";
import { decodeItems, subagentBlob } from "@vandra/app";
import { createContext, useContext, useEffect, useState } from "react";
import { AgentTurn, AgentTurnResult } from "@/components/agent-turn";
import { Marker, MarkerContent } from "@/components/ui/marker";
import { wholeBlobs } from "../node/blobs.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { t } from "../shared/messages.ts";
import { conversation, type Entry } from "./model.ts";
import { turnLabels } from "./turnLabels.ts";

// SubagentsContext lets a turn read what its subagents did.
export const SubagentsContext = createContext<{ client: Remote; session: string } | null>(null);

// maxRead bounds one read of a subagent's items; the Node keeps it within.
const maxRead = 8 << 20;
// every is how often a running subagent is read again.
const every = 2_000;

// SubagentSteps shows what the subagent a tool call started has done, read
// when shown and again while its turn runs.
export function SubagentSteps({
  call,
  running,
  steps,
  asked = false,
}: {
  call: string;
  running: boolean;
  // asked shows what it was asked, where no call says it already.
  asked?: boolean;
  // steps shows the subagent's entries as a turn's parts.
  steps: (entries: Entry[], running: boolean) => Parameters<typeof AgentTurn>[0]["parts"];
}) {
  const ctx = useContext(SubagentsContext);
  const [read, setRead] = useState<{ entries: Entry[]; truncated: boolean } | null>();
  useEffect(() => {
    if (!ctx) return;
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const load = () => {
      wholeBlobs(ctx.client)
        .readBlob(subagentBlob(ctx.session, call), { maxSize: maxRead })
        .then(
          (b) => {
            if (!live) return;
            const items = decodeItems(b);
            setRead({ entries: conversation(items.items, [], ""), truncated: items.truncated });
          },
          () => live && setRead((r) => r ?? null),
        );
      if (running) timer = setTimeout(load, every);
    };
    load();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [ctx, call, running]);
  if (read === undefined)
    return (
      <AgentTurn
        labels={turnLabels()}
        id={`subagent:${call}`}
        status={running ? "running" : "done"}
        parts={[]}
        steps="loading"
      />
    );
  if (read === null || read.entries.length === 0) return <EmptyNote label={t("subagent.none")} />;
  // Its first message is what it was asked, which the call says already.
  const [first, ...rest] = read.entries;
  const shown = !asked && first?.kind === "message" && first.role === "user" ? rest : read.entries;
  const parts = steps(shown, running);
  // Once done, its last message is what it handed back.
  const last = parts.at(-1);
  const end = shown.at(-1);
  if (
    !running &&
    end?.kind === "message" &&
    end.role === "agent" &&
    last?.type === "content" &&
    last.id === end.id
  ) {
    parts[parts.length - 1] = {
      ...last,
      content: <AgentTurnResult>{last.content}</AgentTurnResult>,
    };
  }
  return (
    <div className="grid gap-2">
      {read.truncated && (
        <Marker>
          <MarkerContent>{t("subagent.truncated")}</MarkerContent>
        </Marker>
      )}
      <AgentTurn
        labels={turnLabels()}
        id={`subagent:${call}`}
        status={running ? "running" : "done"}
        parts={parts}
      />
    </div>
  );
}
