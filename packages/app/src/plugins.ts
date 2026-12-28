import type { MessageInitShape } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, command, query } from "./api.ts";
import type {
  ConfiguredPlugin,
  ConfigurePluginSchema,
  Disabled,
  ListedPlugins,
  ListPluginsSchema,
  PluginDetail,
  PluginOutcome,
  PluginStats,
  ReadPluginOpSchema,
  ReadPluginSchema,
  RevokedPlugin,
  RevokePluginSchema,
} from "./gen/vandra/app/v1/plugin_pb.ts";

export * from "./gen/vandra/app/v1/plugin_pb.ts";

export function listPlugins(
  client: Pick<Remote, "query">,
  req: MessageInitShape<typeof ListPluginsSchema> = {},
  signal?: AbortSignal,
): Promise<ListedPlugins> {
  return query(client, API.pluginList, req, signal);
}

export function readPlugin(
  client: Pick<Remote, "query">,
  req: MessageInitShape<typeof ReadPluginSchema>,
  signal?: AbortSignal,
): Promise<PluginDetail> {
  return query(client, API.pluginInfo, req, signal);
}

export function readPluginStats(
  client: Pick<Remote, "query">,
  instance: string,
  signal?: AbortSignal,
): Promise<PluginStats> {
  return query(client, API.pluginStats, { instance }, signal);
}

export function readPluginOp(
  client: Pick<Remote, "query">,
  req: MessageInitShape<typeof ReadPluginOpSchema>,
  signal?: AbortSignal,
): Promise<PluginOutcome> {
  return query(client, API.pluginOp, req, signal);
}

export function configurePlugin(
  client: Pick<Remote, "command">,
  req: MessageInitShape<typeof ConfigurePluginSchema>,
): Promise<ConfiguredPlugin> {
  return command(client, API.pluginConfigure, req);
}

export async function enablePlugin(
  client: Pick<Remote, "command">,
  instance: string,
): Promise<void> {
  await command(client, API.pluginEnable, { instance });
}

export function disablePlugin(
  client: Pick<Remote, "command">,
  instance: string,
  confirm = "",
): Promise<Disabled> {
  return command(client, API.pluginDisable, { instance, confirm });
}

export function revokePlugin(
  client: Pick<Remote, "command">,
  req: MessageInitShape<typeof RevokePluginSchema>,
): Promise<RevokedPlugin> {
  return command(client, API.pluginRevoke, req);
}

export async function restartPlugin(
  client: Pick<Remote, "command">,
  instance: string,
): Promise<void> {
  await command(client, API.pluginRestart, { instance });
}

export async function retryPlugin(
  client: Pick<Remote, "command">,
  instance: string,
): Promise<void> {
  await command(client, API.pluginRetry, { instance });
}
