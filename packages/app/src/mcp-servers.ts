import { fromBinary, type MessageInitShape } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, command, query } from "./api.ts";
import {
  type BuiltinMcpTools,
  type McpSecretEntry,
  type McpServer,
  McpServerSchema,
  type McpServerTestResult,
  type McpServerTool,
  type McpSettings,
  McpSettingsSchema,
  McpTransport,
  type ProjectMcpOverrides,
  ProjectMcpOverridesSchema,
  type SaveMcpServerSchema,
} from "./gen/vandra/app/v1/mcp_servers_pb.ts";

export const MCP_SERVERS = "mcp-servers";
export const MCP_SETTINGS = "mcp-settings";
export const MCP_SETTINGS_ID = "network";
export const PROJECT_MCP_OVERRIDES = "project-mcp-overrides";

export const decodeMcpServer = (data: Uint8Array): McpServer => fromBinary(McpServerSchema, data);
export const decodeMcpSettings = (data: Uint8Array): McpSettings =>
  fromBinary(McpSettingsSchema, data);
export const decodeProjectMcpOverrides = (data: Uint8Array): ProjectMcpOverrides =>
  fromBinary(ProjectMcpOverridesSchema, data);

export {
  type BuiltinMcpTools,
  type McpSecretEntry,
  type McpServer,
  McpServerSchema,
  type McpServerTestResult,
  type McpServerTool,
  type McpSettings,
  McpSettingsSchema,
  McpTransport,
  type ProjectMcpOverrides,
  ProjectMcpOverridesSchema,
};

export type SaveMcpServerInit = MessageInitShape<typeof SaveMcpServerSchema>;
export type McpSettingsInit = MessageInitShape<typeof McpSettingsSchema>;
export type ProjectMcpOverridesInit = MessageInitShape<typeof ProjectMcpOverridesSchema>;

export async function saveMcpServer(
  client: Pick<Remote, "command">,
  init: SaveMcpServerInit,
): Promise<McpServer | undefined> {
  const out = await command(client, API.mcpServerSave, init);
  return out.server;
}

export async function deleteMcpServer(client: Pick<Remote, "command">, id: string): Promise<void> {
  await command(client, API.mcpServerDelete, { id });
}

export async function listMcpServers(client: Pick<Remote, "query">): Promise<McpServer[]> {
  const out = await query(client, API.mcpServerList, {});
  return out.servers;
}

export async function testMcpServer(
  client: Pick<Remote, "query">,
  id: string,
): Promise<McpServerTestResult> {
  return query(client, API.mcpServerTest, { id });
}

export async function listBuiltinMcpTools(client: Pick<Remote, "query">): Promise<BuiltinMcpTools> {
  return query(client, API.mcpServerBuiltin, {});
}

export async function getMcpSettings(client: Pick<Remote, "query">): Promise<McpSettings> {
  return query(client, API.mcpSettingsGet, {});
}

export async function saveMcpSettings(
  client: Pick<Remote, "command">,
  settings: McpSettingsInit,
): Promise<void> {
  await command(client, API.mcpSettingsSave, { settings });
}

export async function setProjectMcpOverrides(
  client: Pick<Remote, "command">,
  path: string,
  overrides: ProjectMcpOverridesInit,
): Promise<void> {
  await command(client, API.projectSetMcpOverrides, { path, overrides });
}

export async function listProjectMcpOverrides(
  client: Pick<Remote, "query">,
): Promise<Record<string, ProjectMcpOverrides>> {
  const out = await query(client, API.projectListMcpOverrides, {});
  return out.overrides;
}
