import { PlusSignIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  type BuiltinMcpTools,
  decodeMcpServer,
  decodeMcpSettings,
  decodeProjectMcpOverrides,
  deleteMcpServer,
  listBuiltinMcpTools,
  MCP_SERVERS,
  MCP_SETTINGS,
  type McpServer,
  type McpServerTestResult,
  type McpSettings,
  McpTransport,
  PROJECT_MCP_OVERRIDES,
  type ProjectMcpOverrides,
  saveMcpServer,
  saveMcpSettings,
  setProjectMcpOverrides,
  testMcpServer,
} from "@vandra/app";
import { useCallback, useEffect, useMemo, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { noRows, useCollection } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { useMasking } from "../shared/Masked.tsx";
import type { MessageKey } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { McpImportJsonDialog, McpServerDialog } from "./McpServerDialogs.tsx";
import {
  emptyForm,
  formFromServer,
  type KnownAgent,
  knownAgents,
  type McpServerForm,
  magpieHubPresetForm,
  mergeMcpServers,
  toggleDisabledToolInit,
  toggleEnabledInit,
} from "./mcpServers.ts";
import type { NodeModel } from "./nodeModels.ts";

const transportBadge = (t: McpTransport): MessageKey => {
  switch (t) {
    case McpTransport.STDIO:
      return "mcpServers.transport.stdio";
    case McpTransport.SSE:
      return "mcpServers.transport.sse";
    default:
      return "mcpServers.transport.http";
  }
};

type OverrideState = "default" | "enable" | "disable";

// McpServersSettings manages Vandra's built-in MCP tools, local MCP Hub
// settings, Network-synced or local external MCP servers, and per-project overrides.
export function McpServersSettings({
  nodes,
  models,
}: {
  nodes: NodeClient[];
  models: Map<string, NodeModel>;
}) {
  const t = useMessages();
  const [held, setHeld] = useState<Record<string, McpServer[] | undefined>>({});
  const hold = useCallback(
    (key: string, servers: McpServer[] | undefined) => setHeld((h) => ({ ...h, [key]: servers })),
    [],
  );
  const servers = mergeMcpServers(nodes.map((n) => held[n.entry.key] ?? []));
  const loaded = nodes.some((n) => held[n.entry.key] !== undefined);
  const target = nodes.find((n) => n.entry.state === "connected") ?? nodes[0];
  const targetModel = target ? models.get(target.entry.key) : undefined;
  const agents = knownAgents(models.values());

  const [editing, setEditing] = useState<McpServerForm | null>(null);
  const [importing, setImporting] = useState(false);
  const [busyId, setBusyId] = useState("");
  const [testingId, setTestingId] = useState("");
  const [probes, setProbes] = useState<Record<string, McpServerTestResult>>({});
  const [expandedTools, setExpandedTools] = useState<Record<string, boolean>>({});
  const [error, setError] = useState("");

  const toggle = async (srv: McpServer, enabled: boolean) => {
    if (!target || busyId) return;
    setBusyId(srv.id);
    setError("");
    try {
      await saveMcpServer(target.client, toggleEnabledInit(srv, enabled));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("mcpServers.saveFailed"));
    } finally {
      setBusyId("");
    }
  };

  const toggleTool = async (srv: McpServer, toolName: string, enabled: boolean) => {
    if (!target || busyId) return;
    setBusyId(srv.id);
    setError("");
    try {
      await saveMcpServer(target.client, toggleDisabledToolInit(srv, toolName, enabled));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("mcpServers.saveFailed"));
    } finally {
      setBusyId("");
    }
  };

  const remove = async (srv: McpServer) => {
    if (!target || busyId) return;
    setBusyId(srv.id);
    setError("");
    try {
      await deleteMcpServer(target.client, srv.id);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("mcpServers.deleteFailed"));
    } finally {
      setBusyId("");
    }
  };

  const probe = async (srv: McpServer) => {
    if (!target || testingId) return;
    setTestingId(srv.id);
    setError("");
    try {
      const res = await testMcpServer(target.client, srv.id);
      setProbes((prev) => ({ ...prev, [srv.id]: res }));
      if (res.ok && res.tools.length > 0) {
        setExpandedTools((prev) => ({ ...prev, [srv.id]: true }));
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : t("mcpServers.testFailed"));
    } finally {
      setTestingId("");
    }
  };

  return (
    <>
      {nodes.map((n) => (
        <HeldMcpServers key={n.entry.key} id={n.entry.key} client={n.client} onHeld={hold} />
      ))}
      <div className="flex flex-col gap-6">
        {target && <BuiltinAndHubSettings client={target.client} />}
        <AgentAppProjectSection title={t("mcpServers.externalSection")}>
          <div className="flex flex-col gap-4">
            <p className="text-muted-foreground text-sm">{t("mcpServers.description")}</p>
            <ItemGroup>
              {loaded && !servers.length && <EmptyNote label={t("mcpServers.empty")} />}
              {servers.map((srv) => (
                <McpServerRow
                  key={srv.id}
                  server={srv}
                  agents={agents}
                  busy={busyId === srv.id}
                  testing={testingId === srv.id}
                  probe={probes[srv.id]}
                  toolsOpen={Boolean(expandedTools[srv.id])}
                  onToggleTools={() =>
                    setExpandedTools((prev) => ({ ...prev, [srv.id]: !prev[srv.id] }))
                  }
                  onToggleTool={(toolName, enabled) => void toggleTool(srv, toolName, enabled)}
                  onToggle={(enabled) => void toggle(srv, enabled)}
                  onTest={() => void probe(srv)}
                  onEdit={() => setEditing(formFromServer(srv))}
                  onDelete={() => void remove(srv)}
                />
              ))}
            </ItemGroup>
            {target && (
              <div className="flex flex-wrap gap-2">
                <Button variant="outline" size="sm" onClick={() => setEditing(emptyForm())}>
                  <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} aria-hidden />
                  {t("mcpServers.add")}
                </Button>
                <Button variant="outline" size="sm" onClick={() => setImporting(true)}>
                  {t("mcpServers.importJson")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setEditing(magpieHubPresetForm())}
                >
                  {t("mcpServers.connectMagpie")}
                </Button>
              </div>
            )}
            {error && <PrivateError>{error}</PrivateError>}
          </div>
        </AgentAppProjectSection>
        {target && targetModel && targetModel.projects.length > 0 && servers.length > 0 && (
          <ProjectOverridesSection
            client={target.client}
            projects={targetModel.projects.map((p) => p.path)}
            servers={servers}
          />
        )}
      </div>
      {target && editing && (
        <McpServerDialog
          client={target.client}
          initial={editing}
          agents={agents}
          onClose={() => setEditing(null)}
        />
      )}
      {target && importing && (
        <McpImportJsonDialog client={target.client} onClose={() => setImporting(false)} />
      )}
    </>
  );
}

function BuiltinAndHubSettings({ client }: { client: Remote }) {
  const t = useMessages();
  const rows = useCollection(client, MCP_SETTINGS);
  const settings: McpSettings | undefined = useMemo(() => {
    const first = (rows ?? noRows)[0];
    return first ? decodeMcpSettings(first.data) : undefined;
  }, [rows]);

  const [builtin, setBuiltin] = useState<BuiltinMcpTools | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    void listBuiltinMcpTools(client)
      .then((res) => {
        if (active) setBuiltin(res);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [client]);

  const disabledSet = useMemo(
    () => new Set(settings?.builtinDisabledTools ?? builtin?.disabledTools ?? []),
    [settings, builtin],
  );
  const hubEnabled = settings?.hubEnabled ?? false;
  const hubOnDemand = settings?.hubToolsOnDemand ?? true;

  const updateSettings = async (patch: {
    builtinDisabledTools?: string[];
    hubEnabled?: boolean;
    hubToolsOnDemand?: boolean;
  }) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await saveMcpSettings(client, {
        builtinDisabledTools: patch.builtinDisabledTools ?? [...disabledSet].sort(),
        hubEnabled: patch.hubEnabled ?? hubEnabled,
        hubToolsOnDemand: patch.hubToolsOnDemand ?? hubOnDemand,
      });
    } catch (e) {
      setError(e instanceof Error ? e.message : t("mcpServers.saveFailed"));
    } finally {
      setBusy(false);
    }
  };

  const toggleBuiltinTool = (name: string, enabled: boolean) => {
    const next = new Set(disabledSet);
    if (enabled) next.delete(name);
    else next.add(name);
    void updateSettings({ builtinDisabledTools: [...next].sort() });
  };

  const totalTools = builtin?.tools.length ?? 0;
  const enabledCount = Math.max(0, totalTools - disabledSet.size);

  return (
    <>
      <AgentAppProjectSection title={t("mcpServers.builtinSection")}>
        <div className="flex flex-col gap-3">
          <p className="text-muted-foreground text-sm">{t("mcpServers.builtinDescription")}</p>
          <ItemGroup>
            <Item size="compact" role="listitem">
              <ItemContent className="min-w-0">
                <ItemTitle>
                  <span>vandra</span>
                  <Badge variant="secondary">{t("mcpServers.builtinBadge")}</Badge>
                </ItemTitle>
                <ItemDescription>
                  {totalTools > 0
                    ? t("mcpServers.builtinToolCount", { enabled: enabledCount, total: totalTools })
                    : t("mcpServers.builtinLoading")}
                </ItemDescription>
              </ItemContent>
              {totalTools > 0 && (
                <ItemActions>
                  <Button variant="ghost" size="sm" onClick={() => setExpanded((prev) => !prev)}>
                    {expanded ? t("mcpServers.hideTools") : t("mcpServers.showTools")}
                  </Button>
                </ItemActions>
              )}
            </Item>
          </ItemGroup>
          {expanded && builtin && (
            <ItemGroup>
              {builtin.tools.map((tool) => {
                const enabled = !disabledSet.has(tool.name);
                return (
                  <Item key={tool.name} size="compact" role="listitem">
                    <ItemContent className="min-w-0">
                      <ItemTitle className="font-mono text-xs">{tool.name}</ItemTitle>
                      {tool.description && (
                        <ItemDescription className="truncate">{tool.description}</ItemDescription>
                      )}
                    </ItemContent>
                    <ItemActions>
                      <Switch
                        aria-label={tool.name}
                        checked={enabled}
                        disabled={busy}
                        onCheckedChange={(v) => toggleBuiltinTool(tool.name, v)}
                      />
                    </ItemActions>
                  </Item>
                );
              })}
            </ItemGroup>
          )}
        </div>
      </AgentAppProjectSection>
      <AgentAppProjectSection title={t("mcpServers.hubSection")}>
        <FieldGroup>
          <Field orientation="responsive">
            <FieldLabel htmlFor="mcp-hub-enabled">{t("mcpServers.hubEnabled")}</FieldLabel>
            <div className="flex">
              <Switch
                id="mcp-hub-enabled"
                checked={hubEnabled}
                disabled={busy}
                onCheckedChange={(v) => void updateSettings({ hubEnabled: v })}
              />
            </div>
            <FieldDescription>{t("mcpServers.hubEnabledHint")}</FieldDescription>
          </Field>
          <Field orientation="responsive">
            <FieldLabel htmlFor="mcp-hub-ondemand">{t("mcpServers.hubOnDemand")}</FieldLabel>
            <div className="flex">
              <Switch
                id="mcp-hub-ondemand"
                checked={hubOnDemand}
                disabled={busy || !hubEnabled}
                onCheckedChange={(v) => void updateSettings({ hubToolsOnDemand: v })}
              />
            </div>
            <FieldDescription>{t("mcpServers.hubOnDemandHint")}</FieldDescription>
          </Field>
          {error && <PrivateError>{error}</PrivateError>}
        </FieldGroup>
      </AgentAppProjectSection>
    </>
  );
}

function ProjectOverridesSection({
  client,
  projects,
  servers,
}: {
  client: Remote;
  projects: string[];
  servers: McpServer[];
}) {
  const t = useMessages();
  const masked = useMasking();
  const rows = useCollection(client, PROJECT_MCP_OVERRIDES);
  const byProject = useMemo(() => {
    const map = new Map<string, ProjectMcpOverrides>();
    for (const r of rows ?? noRows) {
      map.set(r.id, decodeProjectMcpOverrides(r.data));
    }
    return map;
  }, [rows]);

  const [selected, setSelected] = useState(projects[0] ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const activeProject = projects.includes(selected) ? selected : (projects[0] ?? "");
  const current = byProject.get(activeProject);
  const enabledSet = useMemo(() => new Set(current?.enableServers ?? []), [current]);
  const disabledSet = useMemo(() => new Set(current?.disableServers ?? []), [current]);

  const choices = useMemo(
    () =>
      projects.map((p) => ({
        value: p,
        label: masked ? "***" : p,
      })),
    [projects, masked],
  );

  const setOverride = async (serverId: string, next: OverrideState) => {
    if (!activeProject || busy) return;
    const en = new Set(enabledSet);
    const dis = new Set(disabledSet);
    en.delete(serverId);
    dis.delete(serverId);
    if (next === "enable") en.add(serverId);
    if (next === "disable") dis.add(serverId);
    setBusy(true);
    setError("");
    try {
      await setProjectMcpOverrides(client, activeProject, {
        enableServers: [...en].sort(),
        disableServers: [...dis].sort(),
      });
    } catch (e) {
      setError(e instanceof Error ? e.message : t("mcpServers.saveFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AgentAppProjectSection title={t("mcpServers.projectOverridesSection")}>
      <div className="flex flex-col gap-4">
        <p className="text-muted-foreground text-sm">{t("mcpServers.projectOverridesHint")}</p>
        <Field>
          <FieldLabel>{t("mcpServers.projectSelect")}</FieldLabel>
          <Select
            items={choices}
            value={activeProject}
            onValueChange={(v) => {
              if (v !== null) setSelected(v);
            }}
          >
            <SelectTrigger className="w-full" aria-label={t("mcpServers.projectSelect")}>
              <SelectValue>{masked ? "***" : activeProject}</SelectValue>
            </SelectTrigger>
            <SelectContent>
              {choices.map((c) => (
                <SelectItem key={c.value} value={c.value}>
                  {c.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <ItemGroup>
          {servers.map((srv) => {
            const state: OverrideState = enabledSet.has(srv.id)
              ? "enable"
              : disabledSet.has(srv.id)
                ? "disable"
                : "default";
            return (
              <Item key={srv.id} size="compact" role="listitem">
                <ItemContent className="min-w-0">
                  <ItemTitle className="truncate">{masked ? "***" : srv.name}</ItemTitle>
                </ItemContent>
                <ItemActions>
                  <ToggleGroup
                    size="sm"
                    variant="outline"
                    spacing={0}
                    value={[state]}
                    onValueChange={(v: string[]) => {
                      if (v[0]) void setOverride(srv.id, v[0] as OverrideState);
                    }}
                  >
                    <ToggleGroupItem value="default" disabled={busy}>
                      {t("mcpServers.overrideDefault")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="enable" disabled={busy}>
                      {t("mcpServers.overrideEnable")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="disable" disabled={busy}>
                      {t("mcpServers.overrideDisable")}
                    </ToggleGroupItem>
                  </ToggleGroup>
                </ItemActions>
              </Item>
            );
          })}
        </ItemGroup>
        {error && <PrivateError>{error}</PrivateError>}
      </div>
    </AgentAppProjectSection>
  );
}

function HeldMcpServers({
  id,
  client,
  onHeld,
}: {
  id: string;
  client: Remote;
  onHeld: (id: string, servers: McpServer[] | undefined) => void;
}) {
  const rows = useCollection(client, MCP_SERVERS);
  useEffect(() => {
    onHeld(
      id,
      rows === undefined ? undefined : (rows ?? noRows).map((r) => decodeMcpServer(r.data)),
    );
  }, [id, rows, onHeld]);
  useEffect(() => () => onHeld(id, undefined), [id, onHeld]);
  return null;
}

function McpServerRow({
  server,
  agents,
  busy,
  testing,
  probe,
  toolsOpen,
  onToggleTools,
  onToggleTool,
  onToggle,
  onTest,
  onEdit,
  onDelete,
}: {
  server: McpServer;
  agents: KnownAgent[];
  busy: boolean;
  testing: boolean;
  probe: McpServerTestResult | undefined;
  toolsOpen: boolean;
  onToggleTools: () => void;
  onToggleTool: (toolName: string, enabled: boolean) => void;
  onToggle: (enabled: boolean) => void;
  onTest: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const t = useMessages();
  const masked = useMasking();
  const endpoint =
    server.transport === McpTransport.STDIO
      ? [server.command, ...server.args].join(" ")
      : server.url;
  const agentNames =
    server.agents.length === 0
      ? t("mcpServers.allAgents")
      : server.agents.map((id) => agents.find((a) => a.id === id)?.name ?? id).join(", ");
  const secretCount =
    server.transport === McpTransport.STDIO ? server.env.length : server.headers.length;
  const disabledSet = new Set(server.disabledTools);

  return (
    <Item size="compact" role="listitem">
      <ItemContent className="min-w-0">
        <ItemTitle>
          <span className="truncate">{masked ? "***" : server.name}</span>
          <Badge variant="outline">{t(transportBadge(server.transport))}</Badge>
          {server.local && <Badge variant="secondary">{t("mcpServers.localBadge")}</Badge>}
          {server.direct && <Badge variant="outline">{t("mcpServers.directBadge")}</Badge>}
          {!server.enabled && <Badge variant="secondary">{t("mcpServers.disabled")}</Badge>}
          {server.disabledTools.length > 0 && (
            <Badge variant="secondary">
              {t("mcpServers.disabledToolsCount", { count: server.disabledTools.length })}
            </Badge>
          )}
        </ItemTitle>
        <ItemDescription className="truncate">
          {masked ? "***" : endpoint} · {agentNames}
          {secretCount > 0 && ` · ${t("mcpServers.secretsCount", { count: secretCount })}`}
          {server.note && ` · ${masked ? "***" : server.note}`}
        </ItemDescription>
        {probe && (
          <div className="mt-1 flex flex-col gap-2">
            {probe.ok ? (
              <div className="flex items-center gap-2">
                <span role="status" className="text-muted-foreground text-xs">
                  {t("mcpServers.testOk", {
                    count: probe.toolCount,
                    ms: Number(probe.latencyMs),
                  })}
                </span>
                {probe.tools.length > 0 && (
                  <Button variant="ghost" size="sm" onClick={onToggleTools}>
                    {toolsOpen ? t("mcpServers.hideTools") : t("mcpServers.showTools")}
                  </Button>
                )}
              </div>
            ) : (
              <div className="flex items-center gap-2">
                {probe.state === "auth" && (
                  <Badge variant="secondary">{t("mcpServers.authRequired")}</Badge>
                )}
                <PrivateError>
                  {probe.error ||
                    probe.why ||
                    (probe.state === "auth"
                      ? t("mcpServers.testAuth")
                      : t("mcpServers.testFailed"))}
                </PrivateError>
              </div>
            )}
            {probe.ok && toolsOpen && probe.tools.length > 0 && (
              <div className="flex flex-col gap-1 border-l pl-3">
                {probe.tools.map((tool) => {
                  const enabled = !disabledSet.has(tool.name);
                  return (
                    <div key={tool.name} className="flex items-center justify-between gap-2 py-1">
                      <div className="min-w-0">
                        <div className="truncate font-mono text-xs">{tool.name}</div>
                        {tool.description && (
                          <div className="truncate text-muted-foreground text-xs">
                            {tool.description}
                          </div>
                        )}
                      </div>
                      <Switch
                        aria-label={tool.name}
                        checked={enabled}
                        disabled={busy}
                        onCheckedChange={(v) => onToggleTool(tool.name, v)}
                      />
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </ItemContent>
      <ItemActions>
        <Switch
          aria-label={t("mcpServers.enabled")}
          checked={server.enabled}
          disabled={busy}
          onCheckedChange={onToggle}
        />
        <Button variant="ghost" size="sm" disabled={testing || busy} onClick={onTest}>
          {testing ? t("mcpServers.testing") : t("mcpServers.test")}
        </Button>
        <Button variant="ghost" size="sm" disabled={busy} onClick={onEdit}>
          {t("mcpServers.edit")}
        </Button>
        <Button variant="ghost" size="sm" disabled={busy} onClick={onDelete}>
          {t("mcpServers.delete")}
        </Button>
      </ItemActions>
    </Item>
  );
}
