import {
  create,
  type DescMessage,
  fromBinary,
  type MessageInitShape,
  toBinary,
} from "@bufbuild/protobuf";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { API, declared } from "./api.ts";
import {
  AddAgentSchema,
  type AgentConfig,
  AgentConfigSchema,
  type AgentInstallations,
  AgentInstallationsSchema,
  type AgentOperation,
  AgentOperationSchema,
  type AgentRecipe,
  AgentRecipeSchema,
  type AgentSignInEvent,
  AgentSignInEventSchema,
  AgentSignInSchema,
  CancelAgentOperationSchema,
  ConfigureAgentSchema,
  InstallAgentSchema,
  RefreshAgentsSchema,
  RemoveAgentSchema,
  UpdateAgentSchema,
} from "./gen/vandra/app/v1/agent_manage_pb.ts";
import {
  type Agent,
  type ProviderSignInEvent,
  ProviderSignInEventSchema,
  ProviderSignInReplySchema,
  ProviderSignInSchema,
} from "./gen/vandra/app/v1/app_pb.ts";
import { encode } from "./uri.ts";

export * from "./gen/vandra/app/v1/agent_manage_pb.ts";

// The collections of a Node's agent management, each the Node's alone.
export const AGENT_CATALOG = "agent-catalog";
export const AGENT_CONFIGS = "agent-configs";
export const AGENT_INSTALLATIONS = "agent-installations";
export const AGENT_OPERATIONS = "agent-operations";

export const decodeAgentRecipe = (data: Uint8Array): AgentRecipe =>
  fromBinary(AgentRecipeSchema, data);
export const decodeAgentConfig = (data: Uint8Array): AgentConfig =>
  fromBinary(AgentConfigSchema, data);
export const decodeAgentInstallations = (data: Uint8Array): AgentInstallations =>
  fromBinary(AgentInstallationsSchema, data);
export const decodeAgentOperation = (data: Uint8Array): AgentOperation =>
  fromBinary(AgentOperationSchema, data);

// ownProvidersOf lists only the providers an agent explicitly declares.
export function ownProvidersOf(
  agent: Pick<Agent, "ownProvidersSupported" | "ownProviders">,
): { id: string; label: string }[] {
  if (!agent.ownProvidersSupported) return [];
  return agent.ownProviders.map(({ id, name }) => ({ id, label: name || id }));
}

// newOperationId is an id for an install or update, chosen here.
export const newOperationId = (): string => encode(crypto.getRandomValues(new Uint8Array(16)));

function send<D extends DescMessage>(
  client: Pick<Remote, "command">,
  name: string,
  schema: D,
  m: MessageInitShape<D>,
): Promise<CommandOutcome> {
  return client.command(name, toBinary(schema, create(schema, m)));
}

export const addAgent = (
  client: Pick<Remote, "command">,
  m: MessageInitShape<typeof AddAgentSchema>,
) => send(client, "agent.add", AddAgentSchema, m);
export const configureAgent = (
  client: Pick<Remote, "command">,
  m: MessageInitShape<typeof ConfigureAgentSchema>,
) => send(client, "agent.configure", ConfigureAgentSchema, m);
export const removeAgent = (
  client: Pick<Remote, "command">,
  m: MessageInitShape<typeof RemoveAgentSchema>,
) => send(client, "agent.remove", RemoveAgentSchema, m);
// refreshAgents has the Node look again for agent's programs, account and
// latest release, or every agent's for "".
export const refreshAgents = (client: Pick<Remote, "command">, agent = "") =>
  send(client, "agent.refresh", RefreshAgentsSchema, { agent });
export const installAgent = (
  client: Pick<Remote, "command">,
  m: MessageInitShape<typeof InstallAgentSchema>,
) => send(client, "agent.install", InstallAgentSchema, m);
export const updateAgent = (
  client: Pick<Remote, "command">,
  m: MessageInitShape<typeof UpdateAgentSchema>,
) => send(client, "agent.update", UpdateAgentSchema, m);
export const cancelAgentOperation = (client: Pick<Remote, "command">, id: string) =>
  send(client, "agent.cancelOperation", CancelAgentOperationSchema, { id });

// AgentSignInFollow is an agent's sign-in, for this device alone.
export interface AgentSignInFollow {
  // next resolves with the Node's next event, or null once it has ended
  // the channel.
  next(): Promise<AgentSignInEvent | null>;
  // end stops the sign-in.
  end(): void;
}

// signInAgent starts agent's own sign-in on the Node.
export async function signInAgent(
  client: Pick<Remote, "openChannel">,
  agent: string,
): Promise<AgentSignInFollow> {
  const ch = await client.openChannel(
    declared(API.agentSignIn).name,
    toBinary(AgentSignInSchema, create(AgentSignInSchema, { agent })),
  );
  return {
    async next() {
      const data = await ch.recv();
      return data === null ? null : fromBinary(AgentSignInEventSchema, data);
    },
    end: () => ch.abandon(),
  };
}

// ProviderSignInFollow is a local agent account's sign-in, for this device alone.
export interface ProviderSignInFollow {
  // next resolves with the Node's next event, or null once it has ended
  // the channel.
  next(): Promise<ProviderSignInEvent | null>;
  // reply submits the authorization code or callback URL to the Node.
  reply(code: string): Promise<void>;
  // end cancels the sign-in.
  end(): void;
}

// signInProvider starts a local agent account's sign-in on the Node.
export async function signInProvider(
  client: Pick<Remote, "openChannel">,
  provider: string,
): Promise<ProviderSignInFollow> {
  const ch = await client.openChannel(
    declared(API.providerSignIn).name,
    toBinary(ProviderSignInSchema, create(ProviderSignInSchema, { provider })),
  );
  return {
    async next() {
      const data = await ch.recv();
      return data === null ? null : fromBinary(ProviderSignInEventSchema, data);
    },
    async reply(code: string) {
      await ch.send(
        toBinary(ProviderSignInReplySchema, create(ProviderSignInReplySchema, { code })),
      );
    },
    end: () => ch.abandon(),
  };
}
