import {
  AGENT_CATALOG,
  AGENT_CONFIGS,
  AGENT_INSTALLATIONS,
  AGENT_OPERATIONS,
  AGENTS,
  decodeAgent,
  decodeAgentConfig,
  decodeAgentInstallations,
  decodeAgentOperation,
  decodeAgentRecipe,
  decodeUpdate,
  newOperationId,
  UPDATE,
  type Update,
  updateAgent,
  updateAllNodes,
  uriNodeId,
} from "@vandra/app";
import { useEffect, useMemo, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import {
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { useCollections } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { bulkCheck, bulkRefreshAgents } from "./bulkCheck.ts";
import {
  advance,
  answered,
  type BulkUpdate,
  bulkUpdate,
  confirm,
  confirming,
  dropGone,
  underway,
  updateScope,
} from "./bulkUpdate.ts";
import { NodeConnectionMark } from "./ConnectionMark.tsx";
import { type AgentLine, machineAgents } from "./machineAgents.ts";
import { MachineLink } from "./NodeLabel.tsx";
import { relative } from "./PastSessions.tsx";
import { routeHref } from "./route.ts";
import { UpdateConfirm } from "./UpdateConfirm.tsx";
import {
  updateError,
  updateFailure,
  updateOffered,
  updateRefused,
  updateStatus,
} from "./update.ts";

// AllMachinesPage is every machine's Vandra and agents: a section each
// machine, a row each agent, and updating every one that has a newer
// release.
export function AllMachinesPage({ nodes, entryKey }: { nodes: NodeClient[]; entryKey: string }) {
  const clients = nodes.map((n) => n.client);
  const catalogs = useCollections(clients, AGENT_CATALOG);
  const configs = useCollections(clients, AGENT_CONFIGS);
  const installations = useCollections(clients, AGENT_INSTALLATIONS);
  const operations = useCollections(clients, AGENT_OPERATIONS);
  const agents = useCollections(clients, AGENTS);
  const updates = useCollections(clients, UPDATE);
  const [sending, setSending] = useState(false);
  const [checking, setChecking] = useState(false);
  const [checkErrors, setCheckErrors] = useState<Record<string, string>>({});
  const masked = useMasking();
  const [agentErrors, setAgentErrors] = useState<Record<string, string>>({});
  // checkAll has every machine look for its Vandra's and its agents'
  // releases now.
  const checkAll = async () => {
    setChecking(true);
    setCheckErrors({});
    setAgentErrors({});
    try {
      await Promise.all([
        bulkCheck(nodes, (key, answer) => {
          if ("error" in answer) setCheckErrors((errors) => ({ ...errors, [key]: answer.error }));
        }),
        bulkRefreshAgents(nodes, (key, why) =>
          setAgentErrors((errors) => ({ ...errors, [key]: why })),
        ),
      ]);
    } finally {
      setChecking(false);
    }
  };
  // refused are agents' updates the Node would not take, by machine and
  // agent; plan, the machines' own updates of the last "Update all".
  const [refused, setRefused] = useState<Record<string, string>>({});
  const [plan, setPlan] = useState<BulkUpdate>({});
  const machines = useMemo(
    () =>
      nodes.map((node, i) => {
        const row = updates[i]?.find((r) => r.id === UPDATE);
        const update = row && decodeUpdate(row.data);
        const synced =
          node.entry.state === "connected" &&
          !!catalogs[i] &&
          !!configs[i] &&
          !!installations[i] &&
          !!operations[i] &&
          !!agents[i];
        const ops = synced ? operations[i]!.map((r) => decodeAgentOperation(r.data)) : [];
        // Until the Node has told every collection, no row can act.
        const lines = synced
          ? machineAgents({
              catalog: catalogs[i]!.map((r) => decodeAgentRecipe(r.data)),
              configs: configs[i]!.map((r) => decodeAgentConfig(r.data)),
              installations: new Map(
                installations[i]!.map((r) => [r.id, decodeAgentInstallations(r.data)]),
              ),
              operations: ops,
              agents: agents[i]!.map((r) => decodeAgent(r.data)),
            })
          : undefined;
        return { node, update, lines, ops };
      }),
    [nodes, catalogs, configs, installations, operations, agents, updates],
  );
  // The plan goes on as the Node's operations allow: each machine asked
  // once its agents' updates ended, the entry Node last.
  useEffect(() => {
    const { plan: next, ask } = advance(
      dropGone(plan, (key) => nodes.some((n) => n.entry.key === key), t("devices.offline")),
      (key) => machines.find((m) => m.node.entry.key === key && m.lines)?.ops,
    );
    if (ask.length === 0) {
      if (Object.entries(next).some(([k, m]) => m !== plan[k])) setPlan(next);
      return;
    }
    setPlan(next);
    const entry =
      nodes.find((n) => n.entry.key === entryKey && n.entry.state === "connected") ??
      nodes.find((n) => n.entry.state === "connected");
    for (const force of [false, true]) {
      const targets = new Map<string, string>();
      for (const item of ask) {
        if (item.force !== force) continue;
        const id = nodes.find((n) => n.entry.key === item.key)?.entry.node;
        if (entry && id) targets.set(uriNodeId(id), item.key);
        else setPlan((p) => answered(p, item.key, { kind: "failed", error: t("devices.offline") }));
      }
      if (!entry || !targets.size) continue;
      void updateAllNodes(entry.client, newOperationId(), [...targets.keys()], force).then(
        (rows) => {
          for (const [id, key] of targets) {
            const row = rows.find((r) => r.node === id);
            setPlan((p) =>
              answered(
                p,
                key,
                row?.update
                  ? { kind: "taken" }
                  : !force && (row?.code === "running" || row?.code === "installing")
                    ? { kind: "running" }
                    : { kind: "failed", error: row?.error || t("devices.offline") },
              ),
            );
          }
        },
        (e) => {
          for (const key of targets.values())
            setPlan((p) => answered(p, key, { kind: "failed", error: updateError(e) }));
        },
      );
    }
  }, [plan, machines, nodes, entryKey]);
  const vandra = machines.filter(
    (m) =>
      m.node.entry.state === "connected" &&
      m.update &&
      updateOffered(m.update) &&
      !updateRefused(m.update) &&
      !underway(plan, m.node.entry.key),
  );
  const agentUpdates = machines.flatMap((m) =>
    (m.lines ?? []).flatMap((l) =>
      l.action?.kind === "update"
        ? [{ node: m.node, line: l, installation: l.action.installation }]
        : [],
    ),
  );
  const { count, scope } = updateScope(vandra.length, agentUpdates.length);
  const updateAll = async () => {
    setCheckErrors({});
    setSending(true);
    setRefused({});
    const asked: Record<string, string[]> = {};
    const failed: Record<string, string> = {};
    await Promise.all(
      agentUpdates.map(async ({ node, line, installation }) => {
        const operationId = newOperationId();
        let why: string | undefined;
        try {
          const out = await updateAgent(node.client, {
            operationId,
            agent: line.id,
            expectedRevision: line.revision,
            installation,
          });
          if (!out.accepted) why = out.message || out.code;
        } catch (e) {
          why = e instanceof Error ? e.message : String(e);
        }
        if (why !== undefined) failed[`${node.entry.key}:${line.id}`] = why;
        else asked[node.entry.key] = [...(asked[node.entry.key] ?? []), operationId];
      }),
    );
    setRefused(failed);
    setSending(false);
    const keys = new Set([...vandra.map((m) => m.node.entry.key), ...Object.keys(asked)]);
    setPlan((p) => ({
      ...p,
      ...bulkUpdate(
        [...keys].map((key) => ({
          key,
          entry: key === entryKey,
          update: vandra.some((m) => m.node.entry.key === key),
          waitFor: asked[key] ?? [],
        })),
      ),
    }));
  };
  const asking = confirming(plan);
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={t("machine.allTitle")}>
        <section className="flex flex-col gap-2">
          <div className="flex min-h-8 flex-wrap items-center gap-2 px-3">
            <h2 className="font-medium text-muted-foreground text-xs">{t("machine.versions")}</h2>
            <Button
              size="xs"
              variant="ghost"
              className="ms-auto"
              disabled={underway(plan) || sending || checking}
              onClick={() => void checkAll()}
            >
              {checking ? t("update.checking") : t("machine.checkAll")}
            </Button>
            {count > 0 && (
              <Button
                size="xs"
                variant="outline"
                disabled={underway(plan) || sending || checking}
                onClick={() => void updateAll()}
              >
                {t(scope, { n: count })}
              </Button>
            )}
          </div>
          {/* A section each machine, its agents under it: a table of a
              column each agent scrolled sideways, on a phone and wider. */}
          <div className="flex flex-col gap-4">
            {machines.map(({ node, update, lines }, index) => (
              <ItemGroup key={node.entry.key} className="tabular-nums">
                <Item size="compact">
                  <ItemMedia variant="icon" className="text-muted-foreground">
                    <NodeIcon os={node.entry.os} />
                  </ItemMedia>
                  <ItemContent className="min-w-0">
                    <ItemTitle>
                      <MachineLink
                        name={node.entry.name}
                        index={index}
                        href={routeHref({ kind: "nodes", node: node.entry.key }, entryKey)}
                      />
                      <NodeConnectionMark node={node} />
                    </ItemTitle>
                    {agentErrors[node.entry.key] && (
                      <ItemDescription role="alert" className="text-destructive">
                        {privateText(agentErrors[node.entry.key]!, masked)}
                      </ItemDescription>
                    )}
                  </ItemContent>
                  <ItemMeta>
                    <VandraCell
                      update={node.entry.state === "connected" ? update : undefined}
                      waiting={underway(plan, node.entry.key)}
                      error={checkErrors[node.entry.key] ?? plan[node.entry.key]?.error}
                    />
                  </ItemMeta>
                </Item>
                {lines?.map((line) => (
                  <Item key={line.id} size="compact" className="ps-8">
                    <ItemMedia variant="icon" className="text-muted-foreground">
                      {agentIcon(line.recipe?.id ?? line.id)}
                    </ItemMedia>
                    <ItemContent className="min-w-0">
                      <ItemTitle className="font-normal">{line.name}</ItemTitle>
                    </ItemContent>
                    <ItemMeta>
                      <VersionCell line={line} error={refused[`${node.entry.key}:${line.id}`]} />
                    </ItemMeta>
                  </Item>
                ))}
              </ItemGroup>
            ))}
          </div>
        </section>
      </AgentAppPage>
      <UpdateConfirm
        nodes={nodes.filter((n) => asking.includes(n.entry.key))}
        onCancel={() => setPlan((p) => confirm(p, asking, false))}
        onConfirm={() => setPlan((p) => confirm(p, asking, true))}
      />
    </>
  );
}

function VandraCell({
  update,
  waiting,
  error,
}: {
  update: Update | undefined;
  waiting: boolean;
  error: string | undefined;
}) {
  const masked = useMasking();
  if (!update)
    return error ? (
      <span className="inline-flex items-center gap-2">
        <StatusMark tone="destructive" label={privateText(error, masked)} />
        <span className="text-destructive">{t("agents.failed")}</span>
      </span>
    ) : (
      <span className="text-muted-foreground">—</span>
    );
  const status = updateStatus(update, (ms) => relative(ms));
  return (
    <span className="inline-flex items-center gap-2">
      {error ? (
        <StatusMark tone="destructive" label={privateText(error, masked)} />
      ) : (
        <StatusMark
          tone={status.tone}
          busy={status.busy || waiting}
          label={privateText(status.text, masked)}
        />
      )}
      <span className={update.available ? "text-foreground" : "text-muted-foreground"}>
        {t("machine.vandraColumn")} {update.version}
      </span>
      {(error || updateFailure(update)) && (
        <span className="text-destructive">{t("agents.failed")}</span>
      )}
    </span>
  );
}

function VersionCell({ line, error }: { line: AgentLine | undefined; error: string | undefined }) {
  const masked = useMasking();
  if (!line?.version) return <span className="text-muted-foreground">—</span>;
  return (
    <span className="inline-flex items-center gap-2">
      {error ? (
        <StatusMark tone="destructive" label={privateText(error, masked)} />
      ) : (
        <StatusMark
          tone={line.status.tone}
          busy={line.status.busy}
          label={privateText(line.status.label, masked)}
        />
      )}
      <span className={line.latest ? "text-foreground" : "text-muted-foreground"}>
        {line.version}
      </span>
      {error && <span className="text-destructive">{t("agents.failed")}</span>}
    </span>
  );
}
