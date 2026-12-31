import type { Remote } from "@openvandra/keywire/state";
import {
  AGENT_CATALOG,
  AGENT_CONFIGS,
  AGENT_INSTALLATIONS,
  AGENT_OPERATIONS,
  AGENTS,
  type Agent,
  type AgentConfig,
  type AgentInstallations,
  type AgentOperation,
  AgentPhase,
  type AgentRecipe,
  AgentState,
  addAgent,
  decodeAgent,
  decodeAgentConfig,
  decodeAgentInstallations,
  decodeAgentOperation,
  decodeAgentRecipe,
  InstallMethod,
  installAgent,
  updateAgent,
} from "@vandra/app";
import { SettingsMirrors } from "./settings-mirrors.ts";

export interface AssistantData {
  catalog: AgentRecipe[];
  configs: AgentConfig[];
  installations: Map<string, AgentInstallations>;
  operations: AgentOperation[];
  agents: Agent[];
}

export function watchAssistants(
  remote: Remote,
  publish: (data?: AssistantData) => void,
  failed: (error: Error) => void,
) {
  const data: Partial<AssistantData> = {};
  let syncing = false;
  let stopped = false;
  const report = () => {
    if (stopped) return;
    const { catalog, configs, installations, operations, agents } = data;
    publish(
      !syncing && catalog && configs && installations && operations && agents
        ? { catalog, configs, installations, operations, agents }
        : undefined,
    );
  };
  const fail = (error: Error) => {
    stopped = true;
    publish(undefined);
    failed(error);
  };
  const mirrors = new SettingsMirrors((busy) => {
    syncing = busy;
    report();
  }, fail);
  function watch<T>(
    name: string,
    decode: (bytes: Uint8Array) => T,
    save: (rows: Map<string, T>) => void,
  ) {
    mirrors.watch(remote, name, (mirror) => {
      if (!mirror || stopped) return;
      try {
        save(new Map(Array.from(mirror.rows(), (row) => [row.id, decode(row.data)])));
        report();
      } catch (error) {
        fail(error instanceof Error ? error : new Error(String(error)));
      }
    });
  }
  watch(AGENT_CATALOG, decodeAgentRecipe, (rows) => {
    data.catalog = [...rows.values()];
  });
  watch(AGENT_CONFIGS, decodeAgentConfig, (rows) => {
    data.configs = [...rows.values()];
  });
  watch(AGENT_INSTALLATIONS, decodeAgentInstallations, (rows) => {
    data.installations = rows;
  });
  watch(AGENT_OPERATIONS, decodeAgentOperation, (rows) => {
    data.operations = [...rows.values()];
  });
  watch(AGENTS, decodeAgent, (rows) => {
    data.agents = [...rows.values()];
  });
  report();
  return () => {
    stopped = true;
    mirrors.close();
  };
}

export function assistantRows(data: AssistantData) {
  const entries: { id: string; config?: AgentConfig; recipe?: AgentRecipe }[] = [];
  for (const config of data.configs) {
    if (config.removed) continue;
    const recipe =
      config.source.case === "recipe"
        ? data.catalog.find((r) => r.id === config.source.value)
        : undefined;
    entries.push({ id: config.id, config, recipe });
  }
  const taken = new Set(data.configs.map((c) => c.id));
  for (const recipe of data.catalog) {
    const matches = data.configs.filter(
      (c) => c.source.case === "recipe" && c.source.value === recipe.id,
    );
    if (matches.some((c) => !c.removed)) continue;
    let id = matches[0]?.id ?? recipe.id;
    if (!matches.length && taken.has(id)) {
      let suffix = 2;
      const base = recipe.id.slice(0, 24);
      do {
        id = `${base}-${suffix++}`;
      } while (taken.has(id) || data.catalog.some((r) => r.id === id));
    }
    taken.add(id);
    entries.push({ id, recipe });
  }
  return entries.map(({ id, recipe, config }) => {
    const agent = data.agents.find((a) => a.id === id);
    const found = data.installations.get(id);
    const selected = agent?.installation || config?.installation;
    const current = selected
      ? found?.candidates.find((c) => c.id === selected)
      : found?.candidates[0];
    const ops = data.operations
      .filter((o) => o.agent === id)
      .sort((a, b) => Number(b.createdMs - a.createdMs));
    const running = ops.find((o) => !o.endedMs);
    const last = running ?? ops.find((o) => o.revision === config?.revision);
    const method = recipe?.methods.find((m) => m.method !== InstallMethod.UNSPECIFIED);
    const newer = current?.latest?.newer ? current.latest.version : undefined;
    const version = [current?.version || agent?.version, newer].filter(Boolean).join(" → ");
    const problem = last?.error?.message || found?.problem || current?.problem;
    const status: "busy" | "done" | "failed" | undefined = running
      ? "busy"
      : last?.phase === AgentPhase.SUCCEEDED
        ? "done"
        : last
          ? "failed"
          : undefined;
    const action = (): "add" | "update" | "action" | undefined => {
      if (running) return;
      if (!config) return "add";
      if (!recipe) return;
      if (current?.updatable && newer) return "update";
      if (!current && !selected && !config.path && !found?.problem && method) return "action";
    };
    return {
      id,
      name: config?.name || recipe?.name || id,
      ready: agent?.state === AgentState.READY,
      recipe,
      config,
      method,
      userPrefix:
        !!method?.userPrefix &&
        last?.method === method.method &&
        (last.phase === AgentPhase.FAILED || last.phase === AgentPhase.INTERRUPTED) &&
        last.error?.code === "prefix_not_writable",
      current,
      version,
      status,
      problem,
      action: action(),
    } as const;
  });
}

export function runAssistantAction(
  remote: Remote,
  row: ReturnType<typeof assistantRows>[number],
  operationId: string,
) {
  const { id, recipe, config, method, current } = row;
  if (row.action === "add" && recipe)
    return addAgent(remote, {
      id,
      name: recipe.name,
      enabled: true,
      source: { case: "recipe", value: recipe.id },
    });
  if (!config) return;
  const request = { agent: id, expectedRevision: config.revision, operationId };
  if (row.action === "action" && method)
    return installAgent(remote, { ...request, method: method.method, userPrefix: row.userPrefix });
  if (row.action === "update" && current)
    return updateAgent(remote, { ...request, installation: current.id });
}

export type AssistantPreset = "custom" | "herdr" | "rex";

export function customAssistant(id: string, path: string, preset: AssistantPreset) {
  const key = id.trim();
  return {
    id: key,
    name: key,
    enabled: true,
    source: {
      case: "custom" as const,
      value: {
        executable: path.trim(),
        args: preset === "custom" ? [] : [`--backend=${preset}`],
      },
    },
  };
}
