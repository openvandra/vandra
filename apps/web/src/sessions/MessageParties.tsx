import { parseUri, uriNodeId } from "@vandra/app";
import { createContext, Fragment, type ReactNode, useContext, useMemo } from "react";
import { AgentTurnTarget } from "@/components/agent-turn";
import type { NodeClient } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { agentName } from "./agentIcon.tsx";
import type { MessageParty } from "./messageEnvelope.ts";
import { NodeName } from "./NodeLabel.tsx";
import type { NodeModel } from "./nodeModels.ts";
import { routeHref } from "./route.ts";

export function resolveParty(
  party: MessageParty,
  nodes: NodeClient[],
  models: Map<string, NodeModel>,
  entry: string,
) {
  let node: NodeClient | undefined;
  let session: string | undefined;
  try {
    const uri = parseUri(party.uri);
    if (uri.kind === "session") {
      node = nodes.find((n) => n.entry.node && uriNodeId(n.entry.node) === uri.node);
      session = uri.session;
    }
  } catch {
    /* Unknown addresses remain plain text. */
  }
  const model = node && models.get(node.entry.key);
  const known = model?.sessions.find((s) => s.id === session);
  // The machine is named even where it is this one: a conversation's
  // messages come from several.
  const name = node?.entry.name || (party.node === "this Node" ? "" : party.node) || "";
  return {
    title: party.title || known?.title || t("session.untitled"),
    agent: agentName(model?.agents ?? [], party.agent || known?.agent || ""),
    node: name,
    href:
      known && node
        ? routeHref({ kind: "conversation", id: known.id, node: node.entry.key }, entry)
        : undefined,
  };
}

const Parties = createContext<(party: MessageParty) => ReturnType<typeof resolveParty>>(
  (party) => ({
    title: party.title || t("session.untitled"),
    agent: party.agent || "",
    node: party.node === "this Node" ? "" : party.node || "",
    href: undefined,
  }),
);

export function MessageParties({
  nodes,
  models,
  entry,
  children,
}: {
  nodes: NodeClient[];
  models: Map<string, NodeModel>;
  entry: string;
  children: ReactNode;
}) {
  const resolve = useMemo(
    () => (party: MessageParty) => resolveParty(party, nodes, models, entry),
    [nodes, models, entry],
  );
  return <Parties value={resolve}>{children}</Parties>;
}
const useMessageParty = (party: MessageParty) => useContext(Parties)(party);

export function MessagePartyTitle({ party }: { party: MessageParty }) {
  const resolved = useMessageParty(party);
  return (
    <AgentTurnTarget {...(resolved.href ? { href: resolved.href } : {})}>
      {resolved.title}
    </AgentTurnTarget>
  );
}

// MessagePartyMeta says a party's project, agent and machine, then what
// follows, joined by " · "; after what precedes it where lead.
export function MessagePartyMeta({
  party,
  project = false,
  lead = false,
  children,
}: {
  party: MessageParty;
  project?: boolean;
  lead?: boolean;
  children?: ReactNode;
}) {
  const resolved = useMessageParty(party);
  const parts = (
    [
      ["project", project && party.project && <span>{party.project}</span>],
      ["agent", resolved.agent && <span>{resolved.agent}</span>],
      ["node", resolved.node && <NodeName node={{ key: "", name: resolved.node }} />],
      ["more", children],
    ] as const
  ).filter(([, part]) => part);
  return parts.map(([key, part], i) => (
    <Fragment key={key}>
      {(i > 0 || lead) && " · "}
      {part}
    </Fragment>
  ));
}
