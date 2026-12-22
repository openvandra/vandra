// A conversation runs on one machine's agent, fixed once it exists; its
// model requests leave through a machine's agent too: the same by
// default, any other a bridge.
export interface RunsOn {
  node: string;
  agent: string;
}

// Via is where model requests leave: a machine's agent's provider, ""
// for the agent's own sign-in.
export interface Via extends RunsOn {
  provider: string;
}

export const bridges = (runsOn: RunsOn, via: RunsOn) =>
  via.node !== runsOn.node || via.agent !== runsOn.agent;

// ViaAgent is an agent on a machine as the picker lists it: what it can
// send model requests through, its own sign-in ("") among them.
export interface ViaAgent {
  id: string;
  name: string;
  sources: { id: string; name: string }[];
}

export interface AgentFold {
  agent: ViaAgent;
  open: boolean;
}

// agentFolds orders a machine's agents for the picker: the conversation's
// own first, the others as the machine lists them. The own one is open,
// as is the one the current choice is on and any opened by hand; with
// neither on this machine, the first is. One with nothing to send
// through is left out.
export function agentFolds(
  agents: ViaAgent[],
  own: string,
  chosen: string | undefined,
  opened: ReadonlySet<string>,
): AgentFold[] {
  const listed = agents
    .filter((a) => a.sources.length > 0)
    .toSorted((a, b) => Number(b.id === own) - Number(a.id === own));
  const open = (a: ViaAgent) => a.id === own || a.id === chosen || opened.has(a.id);
  const anyOpen = listed.some(open);
  return listed.map((agent, i) => ({ agent, open: open(agent) || (!anyOpen && i === 0) }));
}

// ViaLabel is the composer button's name for a choice, naming only what
// differs from the default, in the picker's order: the machine, the
// agent (by its mark) with its source, then the source and model, then
// the effort.
export interface ViaLabel {
  machine?: string;
  agent?: string;
  text: string;
  full: string;
}

export function viaLabel({
  runsOn,
  via,
  machine,
  source,
  account,
  agentName,
  model,
  effort,
  defaultEffort,
}: {
  runsOn: RunsOn;
  via: Via;
  machine: string;
  // source is the provider's name, unused for an own sign-in.
  source: string;
  account?: string | undefined;
  // agentName names an own sign-in of an agent but the conversation's.
  agentName: string;
  model: string;
  effort?: { id: string; name: string } | undefined;
  defaultEffort?: string | undefined;
}): ViaLabel {
  const otherMachine = via.node !== runsOn.node;
  const otherAgent = via.agent !== runsOn.agent;
  const named = via.provider ? source : otherAgent ? agentName : account;
  // A bridged external provider runs at its default effort; a bridge to an
  // agent's own sign-in carries the chosen effort, so name it when non-default.
  const thinks =
    ((!otherMachine && !otherAgent) || !via.provider) &&
    effort &&
    effort.id !== (defaultEffort ?? "")
      ? effort.name
      : "";
  const text = [named, model, thinks].filter(Boolean).join(" · ");
  return {
    ...(otherMachine ? { machine } : {}),
    ...(otherAgent ? { agent: via.agent } : {}),
    text,
    full: [otherMachine ? machine : "", text].filter(Boolean).join(" · "),
  };
}
