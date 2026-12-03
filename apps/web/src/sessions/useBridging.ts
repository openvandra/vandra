import type { Remote } from "@bowl42/keywire/state";
import { type Agent, type Engine, exitEngines, listEngines, type Provider } from "@vandra/app";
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
  // agents are its agents as its own Node lists them, where this device
  // mirrors it: how each is signed in.
  agents?: Agent[];
  limits: PlanLimits;
}

export interface Bridging {
  // node, client and providers are the Node the conversation is on: its
  // id as bridges name it, and where its bridges are kept.
  node: string;
  client: Pick<Remote, "query">;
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
    const exitRequests = (
      models.get(key ?? "")?.exitParticipation?.off === false
        ? (models.get(key ?? "")?.exits ?? [])
        : []
    )
      .filter((e) => !e.removed)
      .map(async (e) => {
        const here = nodes.find((n) => n.entry.key === key);
        if (!here) return;
        const list = await exitEngines(here.client, e.id).catch(() => []);
        if (turn.current === mine) setEngines((now) => new Map(now).set(`exit:${e.id}`, list));
      });
    void Promise.all([
      Promise.all(exitRequests),
      askEngines(clients, (key, list) => {
        if (turn.current === mine) setEngines((now) => new Map(now).set(key, list));
      }),
    ]).then(() => {
      if (turn.current === mine) setLoading(false);
    });
  }, [nodes, models, key]);
  const forget = useCallback(() => {
    asked.current = false;
    turn.current++;
    setLoading(false);
  }, []);
  const here = nodes.find((n) => n.entry.key === key);
  const model = key === undefined ? undefined : models.get(key);
  if (!here || !model) return undefined;
  const machines = nodes
    .filter((n) => n.entry.node)
    .toSorted(
      (a, b) => Number(b === here) - Number(a === here) || a.entry.name.localeCompare(b.entry.name),
    )
    .map(({ entry }) => ({
      node: entry.node!,
      name: entry.name,
      os: entry.os,
      engines: engines.get(entry.key) ?? [],
      agents: models.get(entry.key)?.agents ?? [],
      // An account is one plan wherever it ran; the sign-in stays this machine's.
      limits: networkLimits(
        models.get(entry.key)?.limits ?? new Map(),
        [...models].flatMap(([k, m]) => (k === entry.key ? [] : [m.limits])),
      ),
    }));
  for (const e of model.exits.filter((e) => model.exitParticipation?.off === false && !e.removed)) {
    machines.push({
      node: `exit:${e.id}`,
      name: e.host?.name ?? "Exit",
      os: undefined,
      engines: engines.get(`exit:${e.id}`) ?? [],
      agents: [],
      limits: new Map(),
    });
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
