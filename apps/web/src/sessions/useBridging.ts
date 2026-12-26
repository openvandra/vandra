import type { Remote } from "@openvandra/keywire/state";
import {
  type Agent,
  type Engine,
  EngineProtection,
  type ExitEngines,
  listEngines,
  type Provider,
} from "@vandra/app";
import { createContext, useCallback, useContext, useRef, useState } from "react";
import type { NodeClient } from "../node/nodes.ts";
import type { NodeModel } from "./nodeModels.ts";
import { networkLimits, type PlanLimits } from "./planLimits.ts";

// BridgeNodes are the Network's machines a conversation can bridge to, or
// start another on, and the Network's id.
export const BridgeNodes = createContext<{
  nodes: NodeClient[];
  models: ReadonlyMap<string, NodeModel>;
  network?: Uint8Array;
}>({ nodes: [], models: new Map() });

export interface BridgeMachine {
  // node is its Node id, as bridges name it.
  node: string;
  name: string;
  os?: string | undefined;
  engines: Engine[];
  fetchedMs?: number;
  // agents are its agents as its own Node lists them, where this device
  // mirrors it: how each is signed in.
  agents?: Agent[];
  // providers are its providers, where this device mirrors it.
  providers?: Provider[];
  limits: PlanLimits;
  // known is whether it has said what it offers: an Exit once the
  // Network has listed it, a machine once it has answered.
  known: boolean;
}

export interface Bridging {
  // node, client and providers are the Node the conversation is on: its
  // id as bridges name it, and where its bridges are kept.
  node: string;
  client: Pick<Remote, "query" | "command">;
  providers: Provider[];
  // machines are the Network's, this one first.
  machines: BridgeMachine[];
  // loading is while machines asked have not all answered.
  loading: boolean;
  // ask asks each machine which of its agents answer bridges, once until
  // forget.
  ask: () => void;
  // forget lets ask ask again, and drops answers still coming.
  forget: () => void;
}

// engineWaitMs bounds how long a machine is waited for: one that has not
// answered by then offers none for now.
const engineWaitMs = 10_000;

// askEngines asks each client which of its agents answer bridges, giving
// each answer as it comes, none for one that fails or is late, and
// resolves once all have.
export function askEngines(
  clients: { key: string; client: Pick<Remote, "query"> }[],
  give: (key: string, engines: Engine[]) => void,
  waitMs = engineWaitMs,
): Promise<void> {
  return Promise.all(
    clients.map(({ key, client }) => {
      let timer: ReturnType<typeof setTimeout> | undefined;
      const late = new Promise<Engine[]>((resolve) => {
        timer = setTimeout(() => resolve([]), waitMs);
      });
      return Promise.race([listEngines(client).catch(() => []), late]).then((engines) => {
        clearTimeout(timer);
        give(key, engines);
      });
    }),
  ).then(() => undefined);
}

// exitMachine is Exit id as the picker shows a machine: what it lends and
// its plans' limits, as the Network last listed them; nothing, and not
// known, before it has.
export function exitMachine(id: string, name: string, listed?: ExitEngines): BridgeMachine {
  return {
    node: `exit:${id}`,
    fetchedMs: Number(listed?.fetchedMs ?? 0),
    name,
    os: undefined,
    engines: listed?.engines?.engines ?? [],
    agents: [],
    limits: new Map((listed?.engines?.limits ?? []).map((row) => [row.provider, row])),
    known: listed?.engines !== undefined,
  };
}

// useBridging is how a conversation on Node key bridges to the Network's
// agents; undefined outside the Network's own workspace.
export function useBridging(key: string | undefined): Bridging | undefined {
  const { nodes, models } = useContext(BridgeNodes);
  const [engines, setEngines] = useState(new Map<string, Engine[]>());
  const [loading, setLoading] = useState(false);
  // Each ask's turn; answers of an earlier one are dropped.
  const turn = useRef(0);
  const asked = useRef(false);
  const ask = useCallback(() => {
    if (asked.current) return;
    asked.current = true;
    const mine = ++turn.current;
    const clients = nodes
      .filter((n) => n.entry.state === "connected")
      .map((n) => ({ key: n.entry.key, client: n.client }));
    setLoading(true);
    // An Exit's offer is not asked here: the Network's Nodes keep it.
    void askEngines(clients, (key, list) => {
      if (turn.current === mine) setEngines((now) => new Map(now).set(key, list));
    }).then(() => {
      if (turn.current === mine) setLoading(false);
    });
  }, [nodes]);
  const forget = useCallback(() => {
    asked.current = false;
    turn.current++;
    setLoading(false);
  }, []);
  const here = nodes.find((n) => n.entry.key === key);
  const model = key === undefined ? undefined : models.get(key);
  if (!here || !model) return undefined;
  const machines: BridgeMachine[] = nodes
    .filter((n) => n.entry.node)
    .toSorted(
      (a, b) => Number(b === here) - Number(a === here) || a.entry.name.localeCompare(b.entry.name),
    )
    .map(({ entry }) => ({
      node: entry.node!,
      name: entry.name,
      os: entry.os,
      engines: engines.get(entry.key) ?? [],
      known: engines.has(entry.key),
      agents: models.get(entry.key)?.agents ?? [],
      providers: models.get(entry.key)?.providers ?? [],
      // An account is one plan wherever it ran; the sign-in stays this machine's.
      limits: networkLimits(
        models.get(entry.key)?.limits ?? new Map(),
        [...models].flatMap(([k, m]) => (k === entry.key ? [] : [m.limits])),
      ),
    }));
  for (const e of model.exits.filter((e) => model.exitParticipation?.off === false && !e.removed)) {
    machines.push(exitMachine(e.id, e.host?.name ?? "Exit", model.exitEngines.get(e.id)));
  }
  return {
    node: here.entry.node ?? "",
    client: here.client,
    providers: model.providers.filter((p) => !p.exitId || model.exitParticipation?.off === false),
    machines,
    loading,
    ask,
    forget,
  };
}

// Match the Node's discovery lifetime and accepted relay clock skew.
const exitDiscoveryTTL = 300_000;
const maxRelaySkew = 24 * 60 * 60 * 1000;

export function exitProtection(
  level: EngineProtection,
  fetched: number | undefined,
  now: number,
  plaintextFallback = false,
) {
  if (!fetched || fetched > now + maxRelaySkew || now - fetched >= exitDiscoveryTTL) {
    return "unverified";
  }
  // The Exit runs the agent without its protected storage.
  if (plaintextFallback) {
    return "plaintext_fallback";
  }
  switch (level) {
    case EngineProtection.STANDARD:
      return "standard";
    case EngineProtection.PROTECTED_EPHEMERAL:
      return "protected_ephemeral";
    default:
      return "unverified";
  }
}
