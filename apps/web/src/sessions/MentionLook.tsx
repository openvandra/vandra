import { BubbleChatIcon, File01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { RefTag } from "@vandra/app";
import { createContext, useContext } from "react";
import { ChipDetail } from "@/components/chip";
import { MessageMentionLabel } from "@/components/user-message";
import { agentIcon } from "./agentIcon.tsx";
import type { NodeModel } from "./nodeModels.ts";
import { projectDir } from "./projects.ts";
import { modelsWith } from "./providers.ts";
import { mentionTag, nodeOf } from "./refMentions.ts";
import { projectOf } from "./startSuggestions.ts";
import { BridgeNodes } from "./useBridging.ts";

// MentionHere is the key of the Node a message is written or read on,
// whose name a mention leaves out.
export const MentionHere = createContext<string | undefined>(undefined);

// MentionLook is how a mention shows in the composer (chip) or a sent
// message: its agent's mark, its name as it was written (a new
// conversation's model), then a new one's provider, its project and, if
// not this one, its machine. What it was called then is what it shows;
// where its Node is mirrored here, the Node fills in what was not
// written. A conversation of no known agent shows a bubble; a file, a page.
export function MentionLook({ id, label, chip }: { id: string; label: string; chip?: boolean }) {
  const { nodes, models, network } = useContext(BridgeNodes);
  const here = useContext(MentionHere);
  const tag = mentionTag(id, label);
  if (!tag) {
    // A file, by its path.
    return (
      <>
        <HugeiconsIcon icon={File01Icon} strokeWidth={2} />
        <span className="truncate">{label}</span>
      </>
    );
  }
  const on = tag.uri
    ? nodeOf(
        nodes.map((n) => n.entry),
        network,
        tag.uri,
      )
    : undefined;
  const model = on && models.get(on.key);
  const look = tag.name === "start" ? startLook(tag, model) : refLook(tag, model);
  const machine = on ? on.key !== here && on.name : tag.attrs.node;
  const detail = [look.provider, look.project, machine].filter(Boolean).join(" · ");
  const name = label || look.name;
  // A new one's name stays whole; where it is is cut short first.
  const keep = tag.name === "start" ? "shrink-0" : undefined;
  return (
    <>
      {look.agent ? agentIcon(look.agent) : <HugeiconsIcon icon={BubbleChatIcon} strokeWidth={2} />}
      {chip ? (
        <span className={keep ?? "truncate"}>{name}</span>
      ) : (
        <MessageMentionLabel className={keep}>{name}</MessageMentionLabel>
      )}
      {detail && <ChipDetail>{detail}</ChipDetail>}
    </>
  );
}

type Look = { name: string; agent?: string | undefined; provider?: string; project?: string };

// startLook is a new conversation's: its model by name where the Node
// still offers it.
function startLook(tag: RefTag, model: NodeModel | undefined): Look {
  const a = tag.attrs;
  const agent = tag.uri?.agent;
  const kind = model?.agents.find((x) => x.id === agent);
  const provider = model?.providers.find((p) => p.id === a.provider);
  const offered = kind && modelsWith(kind, provider).find((m) => m.id === (a.model ?? ""));
  return {
    name: offered?.name || a.model || agent || "",
    agent,
    provider: a["provider-name"] || provider?.name || "",
    project: a.project || (a.cwd && model ? projectOf(a.cwd, model.projects) : ""),
  };
}

// refLook is a conversation's, or another thing's, as it was written.
function refLook(tag: RefTag, model: NodeModel | undefined): Look {
  const a = tag.attrs;
  const row = tag.uri?.session ? model?.sessions.find((s) => s.id === tag.uri?.session) : undefined;
  const cwd = row && !row.scratch && !row.home ? projectDir(row) : "";
  return {
    name: a.title || a.project || a.node || a.agent || "",
    agent: a.agent || row?.agent,
    project: a.project || (cwd && model ? projectOf(cwd, model.projects) : ""),
  };
}
