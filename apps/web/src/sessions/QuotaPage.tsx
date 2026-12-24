import { ChartColumnIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { openBridge, readLimits } from "@vandra/app";
import { useEffect, useRef, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { Empty, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { toast } from "@/components/ui/toast";
import type { NodeClient } from "../node/nodes.ts";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { bridgeName } from "./bridge.ts";
import type { NodeModel } from "./nodeModels.ts";
import { networkLimits } from "./planLimits.ts";
import { type MoveTo, QuotaBoard } from "./QuotaBoard.tsx";
import { type QuotaExit, type QuotaNode, quotaTabs } from "./quotaSources.ts";

// quotaInputs are the Network's machines and Exits as the quota page
// reads them from the Nodes' mirrors.
export function quotaInputs(
  nodes: NodeClient[],
  models: ReadonlyMap<string, NodeModel>,
): { machines: QuotaNode[]; exits: QuotaExit[] } {
  const machines = nodes.flatMap(({ entry }) => {
    const model = models.get(entry.key);
    if (!model || !entry.node) return [];
    return [
      {
        key: entry.key,
        node: entry.node,
        name: entry.name,
        agents: model.agents,
        providers: model.providers,
        // An account is one plan wherever it ran; the sign-in stays this machine's.
        limits: networkLimits(
          model.limits,
          [...models].flatMap(([k, m]) => (k === entry.key ? [] : [m.limits])),
        ),
        sessions: model.sessions,
      },
    ];
  });
  const exits = new Map<string, QuotaExit>();
  for (const model of models.values()) {
    if (model.exitParticipation?.off !== false) continue;
    for (const e of model.exits) {
      const listed = model.exitEngines.get(e.id)?.engines;
      if (e.removed || exits.has(e.id) || !listed) continue;
      exits.set(e.id, {
        id: e.id,
        name: e.host?.name || "Exit",
        engines: listed.engines,
        limits: new Map(listed.limits.map((row) => [row.provider, row])),
      });
    }
  }
  return { machines, exits: [...exits.values()] };
}

// QuotaPage is every quota the Network's sessions can use, and which
// use each; sessions are moved between them by hand.
export function QuotaPage({
  nodes,
  models,
  href,
}: {
  nodes: NodeClient[];
  models: ReadonlyMap<string, NodeModel>;
  href: (nodeKey: string, session: string) => string;
}) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(timer);
  }, []);
  // Plans an agent says only when asked, as agy does, are read while the
  // page is looked at: again every few minutes, each Node bounding how
  // often its agents read.
  const clients = useRef(nodes);
  clients.current = nodes;
  const keys = nodes.map((n) => n.entry.key).join(" ");
  useEffect(() => {
    if (!keys) return;
    const ask = () => {
      if (document.hidden) return;
      for (const n of clients.current) void readLimits(n.client).catch(() => undefined);
    };
    ask();
    const timer = setInterval(ask, 5 * 60_000);
    return () => clearInterval(timer);
  }, [keys]);
  const { machines, exits } = quotaInputs(nodes, models);
  const tabs = quotaTabs(machines, exits, now);

  const onMove: MoveTo = async (session, to, plan) => {
    const client = nodes.find((n) => n.entry.key === session.nodeKey)?.client;
    const model = models.get(session.nodeKey);
    if (!client || !model) return false;
    try {
      let provider: string;
      if ("bridge" in plan) {
        // Named as the model picker names a bridge: machine, then agent.
        const machine =
          to.ref.kind === "exit"
            ? to.name
            : (machines.find((m) => m.node === plan.bridge.node)?.name ?? "");
        const engine = tabs.find((tab) => tab.agent === plan.bridge.engine)?.name ?? "";
        provider = await openBridge(client, { ...plan.bridge, name: bridgeName(machine, engine) });
      } else provider = plan.provider;
      const out = await model.commands.setModel(session.id, {
        provider,
        model: plan.model,
        effort: plan.effort,
      });
      if (!out.accepted) throw new Error(out.message);
      return true;
    } catch (error) {
      toast.add({
        title: t("quota.moveFailed"),
        description: privateText(error instanceof Error ? error.message : String(error)),
      });
      return false;
    }
  };

  return (
    <>
      <AgentAppHeader />
      <QuotaBoard
        title={t("quota.title")}
        empty={
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <HugeiconsIcon icon={ChartColumnIcon} strokeWidth={2} />
              </EmptyMedia>
              <EmptyTitle>{t("quota.none")}</EmptyTitle>
            </EmptyHeader>
          </Empty>
        }
        tabs={tabs}
        nodes={machines}
        now={now}
        href={(s) => href(s.nodeKey, s.id)}
        onMove={onMove}
      />
    </>
  );
}
