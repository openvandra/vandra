import {
  type McpSecretEntry,
  type McpServer,
  McpTransport,
  type SaveMcpServerInit,
} from "@vandra/app";
import type { NodeModel } from "./nodeModels.ts";

export type TransportChoice = "http" | "sse" | "stdio";

export interface SecretRow {
  id: string;
  key: string;
  value: string;
  // kept marks an existing entry whose secret stays on the Node unless a
  // replacement value is entered.
  kept: boolean;
  hint: string;
}

let nextRowId = 1;
export function newSecretRow(key = "", value = ""): SecretRow {
  return { id: `row-${nextRowId++}`, key, value, kept: false, hint: "" };
}

export interface McpServerForm {
  id: string;
  name: string;
  transport: TransportChoice;
  command: string;
  argsText: string;
  url: string;
  envRows: SecretRow[];
  headerRows: SecretRow[];
  enabled: boolean;
  agents: string[];
  note: string;
  disabledTools: string[];
  startupTimeoutSec: string;
  callTimeoutSec: string;
  idleTimeoutSec: string;
  keepAlive: boolean;
  local: boolean;
  direct: boolean;
}

export interface KnownAgent {
  id: string;
  name: string;
}

const namePattern = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/;

export function transportChoice(t: McpTransport): TransportChoice {
  switch (t) {
    case McpTransport.STDIO:
      return "stdio";
    case McpTransport.SSE:
      return "sse";
    default:
      return "http";
  }
}

export function transportProto(t: TransportChoice): McpTransport {
  switch (t) {
    case "stdio":
      return McpTransport.STDIO;
    case "sse":
      return McpTransport.SSE;
    default:
      return McpTransport.HTTP;
  }
}

// mergeMcpServers combines each Node's mirrored mcp-servers rows, keeping
// the newest revision per id and sorting by name.
export function mergeMcpServers(lists: McpServer[][]): McpServer[] {
  const byId = new Map<string, McpServer>();
  for (const list of lists) {
    for (const srv of list) {
      const prev = byId.get(srv.id);
      if (!prev || srv.updatedMs > prev.updatedMs) {
        byId.set(srv.id, srv);
      }
    }
  }
  return [...byId.values()].sort(
    (a, b) => a.name.toLowerCase().localeCompare(b.name.toLowerCase()) || a.id.localeCompare(b.id),
  );
}

// knownAgents collects every installed or missing agent id across the
// Network's Nodes for the per-agent filter selector.
export function knownAgents(models: Iterable<NodeModel>): KnownAgent[] {
  const byId = new Map<string, string>();
  for (const m of models) {
    for (const a of m.agents) {
      if (!byId.has(a.id)) byId.set(a.id, a.name || a.id);
    }
    for (const a of m.missing) {
      if (!byId.has(a.id)) byId.set(a.id, a.name || a.id);
    }
  }
  return [...byId.entries()]
    .map(([id, name]) => ({ id, name }))
    .sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

function rowsFromEntries(entries: readonly McpSecretEntry[]): SecretRow[] {
  return entries.map((e) => ({
    id: `kept-${e.name}`,
    key: e.name,
    value: "",
    kept: true,
    hint: e.hint,
  }));
}

export function emptyForm(): McpServerForm {
  return {
    id: "",
    name: "",
    transport: "http",
    command: "",
    argsText: "",
    url: "",
    envRows: [],
    headerRows: [],
    enabled: true,
    agents: [],
    note: "",
    disabledTools: [],
    startupTimeoutSec: "",
    callTimeoutSec: "",
    idleTimeoutSec: "",
    keepAlive: false,
    local: false,
    direct: false,
  };
}

// magpieHubPresetForm returns a ready-to-edit form for connecting an
// external Streamable HTTP MCP Hub endpoint such as Magpie's /mcp/magpie/hub.
export function magpieHubPresetForm(): McpServerForm {
  return {
    ...emptyForm(),
    name: "magpie",
    transport: "http",
    url: "http://127.0.0.1:3425/mcp/magpie/hub",
    headerRows: [newSecretRow("Authorization", "")],
    direct: true,
    note: "External MCP hub",
  };
}

export function formFromServer(srv: McpServer): McpServerForm {
  return {
    id: srv.id,
    name: srv.name,
    transport: transportChoice(srv.transport),
    command: srv.command,
    argsText: srv.args.join("\n"),
    url: srv.url,
    envRows: rowsFromEntries(srv.env),
    headerRows: rowsFromEntries(srv.headers),
    enabled: srv.enabled,
    agents: [...srv.agents],
    note: srv.note,
    disabledTools: [...srv.disabledTools],
    startupTimeoutSec: srv.startupTimeoutSec > 0 ? String(srv.startupTimeoutSec) : "",
    callTimeoutSec: srv.callTimeoutSec > 0 ? String(srv.callTimeoutSec) : "",
    idleTimeoutSec: srv.idleTimeoutSec > 0 ? String(srv.idleTimeoutSec) : "",
    keepAlive: srv.keepAlive,
    local: srv.local,
    direct: srv.direct,
  };
}

export function parseArgsLines(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
}

export function validServerName(name: string): boolean {
  const trimmed = name.trim();
  if (!namePattern.test(trimmed)) return false;
  const lower = trimmed.toLowerCase();
  return lower !== "vandra" && !lower.startsWith("vandra_");
}

export function validServerUrl(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  try {
    const parsed = new URL(trimmed);
    return (parsed.protocol === "http:" || parsed.protocol === "https:") && parsed.host.length > 0;
  } catch {
    return false;
  }
}

function parseTimeout(raw: string, max: number): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return 0;
  if (!/^\d+$/.test(trimmed)) return null;
  const n = Number(trimmed);
  if (!Number.isSafeInteger(n) || n < 0 || n > max) return null;
  return n;
}

export type FormValidation =
  | { ok: true; init: SaveMcpServerInit }
  | { ok: false; reason: "name" | "command" | "url" | "secretKey" | "timeout" };

function collectSecrets(rows: readonly SecretRow[]): {
  values: Record<string, string>;
  keep: string[];
  invalid: boolean;
} {
  const values: Record<string, string> = {};
  const keep: string[] = [];
  for (const row of rows) {
    const key = row.key.trim();
    if (!key && !row.value && !row.kept) continue;
    if (!key) return { values, keep, invalid: true };
    if (row.value !== "") {
      values[key] = row.value;
    } else if (row.kept) {
      keep.push(key);
    } else {
      values[key] = "";
    }
  }
  return { values, keep, invalid: false };
}

export function buildSaveInit(form: McpServerForm): FormValidation {
  const name = form.name.trim();
  if (!validServerName(name)) return { ok: false, reason: "name" };
  const startupTimeoutSec = parseTimeout(form.startupTimeoutSec, 600);
  const callTimeoutSec = parseTimeout(form.callTimeoutSec, 600);
  const idleTimeoutSec = parseTimeout(form.idleTimeoutSec, 3600);
  if (startupTimeoutSec === null || callTimeoutSec === null || idleTimeoutSec === null) {
    return { ok: false, reason: "timeout" };
  }
  const common = {
    id: form.id,
    name,
    transport: transportProto(form.transport),
    enabled: form.enabled,
    agents: [...form.agents].sort(),
    note: form.note.trim(),
    disabledTools: [...form.disabledTools].sort(),
    startupTimeoutSec,
    callTimeoutSec,
    idleTimeoutSec,
    keepAlive: form.keepAlive,
    local: form.local,
    direct: form.direct,
  };
  if (form.transport === "stdio") {
    const command = form.command.trim();
    if (!command) return { ok: false, reason: "command" };
    const env = collectSecrets(form.envRows);
    if (env.invalid) return { ok: false, reason: "secretKey" };
    return {
      ok: true,
      init: {
        ...common,
        command,
        args: parseArgsLines(form.argsText),
        env: env.values,
        keepEnv: env.keep,
      },
    };
  }
  const url = form.url.trim();
  if (!validServerUrl(url)) return { ok: false, reason: "url" };
  const headers = collectSecrets(form.headerRows);
  if (headers.invalid) return { ok: false, reason: "secretKey" };
  return {
    ok: true,
    init: {
      ...common,
      url,
      headers: headers.values,
      keepHeaders: headers.keep,
    },
  };
}

function baseUpdateInit(srv: McpServer): SaveMcpServerInit {
  const common = {
    id: srv.id,
    name: srv.name,
    transport: srv.transport,
    enabled: srv.enabled,
    agents: [...srv.agents],
    note: srv.note,
    disabledTools: [...srv.disabledTools],
    startupTimeoutSec: srv.startupTimeoutSec,
    callTimeoutSec: srv.callTimeoutSec,
    idleTimeoutSec: srv.idleTimeoutSec,
    keepAlive: srv.keepAlive,
    local: srv.local,
    direct: srv.direct,
  };
  if (srv.transport === McpTransport.STDIO) {
    return {
      ...common,
      command: srv.command,
      args: [...srv.args],
      keepEnv: srv.env.map((e) => e.name),
    };
  }
  return {
    ...common,
    url: srv.url,
    keepHeaders: srv.headers.map((h) => h.name),
  };
}

// toggleEnabledInit builds a SaveMcpServerInit that toggles only enabled
// while preserving every stored secret entry on the Node.
export function toggleEnabledInit(srv: McpServer, enabled: boolean): SaveMcpServerInit {
  return { ...baseUpdateInit(srv), enabled };
}

// toggleDisabledToolInit enables or disables a single tool on srv while
// preserving all other fields and stored secrets.
export function toggleDisabledToolInit(
  srv: McpServer,
  toolName: string,
  enabled: boolean,
): SaveMcpServerInit {
  const set = new Set(srv.disabledTools);
  if (enabled) {
    set.delete(toolName);
  } else {
    set.add(toolName);
  }
  return { ...baseUpdateInit(srv), disabledTools: [...set].sort() };
}

function stringMap(v: unknown): Record<string, string> {
  if (!v || typeof v !== "object" || Array.isArray(v)) return {};
  const out: Record<string, string> = {};
  for (const [k, val] of Object.entries(v as Record<string, unknown>)) {
    if (typeof val === "string" && k.trim()) out[k.trim()] = val;
  }
  return out;
}

export type ParsedJsonImport =
  | { ok: true; servers: SaveMcpServerInit[] }
  | { ok: false; reason: "json" | "empty" | "entry" };

// parseMcpServersJson parses standard Claude/Cursor/MCP JSON snippets
// (either {"mcpServers": {...}} or a bare map of name -> server config).
export function parseMcpServersJson(raw: string): ParsedJsonImport {
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return { ok: false, reason: "json" };
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    return { ok: false, reason: "json" };
  }
  const root = parsed as Record<string, unknown>;
  const container =
    root.mcpServers && typeof root.mcpServers === "object" && !Array.isArray(root.mcpServers)
      ? (root.mcpServers as Record<string, unknown>)
      : root.servers && typeof root.servers === "object" && !Array.isArray(root.servers)
        ? (root.servers as Record<string, unknown>)
        : root;
  const entries = Object.entries(container);
  if (entries.length === 0) return { ok: false, reason: "empty" };

  const out: SaveMcpServerInit[] = [];
  for (const [rawName, rawCfg] of entries) {
    const name = rawName.trim();
    if (!validServerName(name) || !rawCfg || typeof rawCfg !== "object" || Array.isArray(rawCfg)) {
      return { ok: false, reason: "entry" };
    }
    const cfg = rawCfg as Record<string, unknown>;
    const rawUrl =
      typeof cfg.url === "string"
        ? cfg.url
        : typeof cfg.serverUrl === "string"
          ? cfg.serverUrl
          : typeof cfg.httpUrl === "string"
            ? cfg.httpUrl
            : "";
    const rawCmd = typeof cfg.command === "string" ? cfg.command.trim() : "";
    const rawType = String(cfg.type ?? cfg.transport ?? "").toLowerCase();
    const enabled = cfg.enabled === undefined ? true : Boolean(cfg.enabled);
    if (rawUrl) {
      if (!validServerUrl(rawUrl)) return { ok: false, reason: "entry" };
      const transport = rawType === "sse" ? McpTransport.SSE : McpTransport.HTTP;
      out.push({
        name,
        transport,
        url: rawUrl.trim(),
        headers: stringMap(cfg.headers),
        enabled,
      });
    } else if (rawCmd) {
      const args = Array.isArray(cfg.args)
        ? cfg.args.filter((a): a is string => typeof a === "string")
        : [];
      out.push({
        name,
        transport: McpTransport.STDIO,
        command: rawCmd,
        args,
        env: stringMap(cfg.env),
        enabled,
      });
    } else {
      return { ok: false, reason: "entry" };
    }
  }
  return { ok: true, servers: out };
}
