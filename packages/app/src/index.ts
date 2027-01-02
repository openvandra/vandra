import {
  create,
  type DescMethodUnary,
  fromBinary,
  type MessageInitShape,
  toBinary,
} from "@bufbuild/protobuf";
import type { BlobStreamSource, CommandOutcome, Remote } from "@openvandra/keywire/state";
import { API, command, declared, query } from "./api.ts";
import { commandResult } from "./command.ts";
import {
  type AdmissionSettings,
  AdmissionSettingsSchema,
  type Agent,
  type AgentProcess,
  AgentProcessSchema,
  AgentSchema,
  AnswerSecretSchema,
  type ChangeScope,
  type Changes,
  type Checkout,
  type CloudflareConnect,
  CloudflareConnectSchema,
  ConfigureAdmissionSchema,
  ConnectCloudflareSchema,
  type Connection,
  ConnectionSchema,
  type CreatedSession,
  CreatedSessionSchema,
  type Device,
  DeviceSchema,
  type Directories,
  DisconnectCloudflareSchema,
  type FoundFiles,
  type Handoff,
  type HourUsage,
  HourUsageSchema,
  type Https,
  HttpsSchema,
  type Invite,
  type Item,
  ItemSchema,
  type Items,
  ItemsSchema,
  type Lan,
  LanSchema,
  type MachineResources,
  MachineResourcesSchema,
  type MissingAgent,
  MissingAgentSchema,
  type ModelCall,
  ModelCallSchema,
  type ModelCalls,
  ModelCallsSchema,
  ModelIdsSchema,
  type Pairing,
  PairingSchema,
  type Password,
  PasswordSchema,
  type PastSession,
  PastSessionSchema,
  type PathEntry,
  type PathInfo,
  PathKind,
  type Prices,
  PricesSchema,
  type Provider,
  type ProviderCatalog,
  type ProviderKind,
  type ProviderLimits,
  ProviderLimitsSchema,
  type ProviderModelList,
  type ProviderMoveSource,
  type ProviderResolution,
  ProviderSchema,
  type ProviderTarget,
  ReadLimitsSchema,
  type Relays,
  RelaysSchema,
  RenameNetworkSchema,
  type Request,
  RequestSchema,
  type Scratch,
  ScratchSchema,
  type SearchResults,
  type Session,
  type SessionCommands,
  SessionCommandsSchema,
  SessionSchema,
  type SessionUsage,
  SessionUsageSchema,
  type StartChoiceSchema,
  type TranscriptLoad,
  TranscriptLoadSchema,
  type Turn,
  TurnSchema,
  type Worktrees,
} from "./gen/vandra/app/v1/app_pb.ts";
import type { Engine } from "./gen/vandra/app/v1/bridge_pb.ts";
import { type Prompt, PromptSchema } from "./gen/vandra/app/v1/prompts_pb.ts";
import type { ProviderAdminUI } from "./gen/vandra/app/v1/provider_plugin_pb.ts";
import { newId } from "./uri.ts";

export * from "./agents.ts";
export * from "./child-defaults.ts";
export * from "./compat.ts";
export * from "./events.ts";
export {
  MethodKind,
  method as declaredMethod,
  type Surface,
  surface as declaredSurfaces,
} from "./gen/vandra/app/v1/api_options_pb.ts";
export * from "./gen/vandra/app/v1/app_pb.ts";
export {
  type Engine,
  EngineProtection,
  type EngineProvider,
  EngineSchema,
} from "./gen/vandra/app/v1/bridge_pb.ts";
export * from "./gen/vandra/app/v1/prompts_pb.ts";
export { type RelaySource, RelaySourceKind } from "./gen/vandra/app/v1/relay_sync_pb.ts";
export * from "./links.ts";
export * from "./live.ts";
export * from "./provider-link.ts";
export * from "./refs.ts";
export * from "./shown.ts";
export * from "./update.ts";
export * from "./uri.ts";

export const AGENTS = "agents";
export const MISSING_AGENTS = "missing-agents";
export const PROVIDERS = "providers";
export const LIMITS = "limits";
// limitsId names a provider's plan observations, or the agent's own sign-in.
export const limitsId = (provider: string, agent: string) => provider || `home:${agent}`;
// readLimits asks a Node to read the plans its agents say only when asked;
// each agent bounds how often it reads.
export const readLimits = (client: Pick<Remote, "command">) =>
  commandResult(
    client,
    declared(API.agentRefreshLimits).name,
    toBinary(ReadLimitsSchema, create(ReadLimitsSchema, {})),
  );
export const SESSIONS = "sessions";
export const REQUESTS = "requests";
// PROMPTS holds what agents offer a person without waiting, such as a
// link to open: only the Network's kept devices read it.
export const PROMPTS = "prompts";
export const HISTORY = "history";
export const USAGE = "usage";
export const USAGE_HOURS = "usage-hours";
export const AGENT_COMMANDS = "agent-commands";
export const DEVICES = "devices";
export const PAIRINGS = "pairings";
// CONNECTIONS holds how a Node is connected now: to each device and Node by
// its key, and to each relay it is registered at.
export const CONNECTIONS = "connections";
export const HTTPS = "https";
export const LAN = "lan";
export const PASSWORD = "password";
export const PROJECTS = "projects";
export const PRICES = "prices";
export const SCRATCH = "scratch";
// LOADING holds a row, by session id, for each transcript the Node is
// still reading before it can serve it.
export const LOADING = "loading";
// PROCESSES holds a row, by session id, for each agent process the Node
// runs for a session now.
export const PROCESSES = "processes";
export const RESOURCES = "resources";
export const MEMORY_POLICY = "memory-policy";
export const decodeMachineResources = (data: Uint8Array): MachineResources =>
  fromBinary(MachineResourcesSchema, data);
// usageId names a session's row in USAGE.
export const usageId = (agent: string, native: string) => `${agent}:${native}`;
export const transcriptLog = (session: string) => `transcript/${session}`;
export const turnsCollection = (session: string) => `turns/${session}`;
// modelCallsCollection holds a session's requests to its model: row
// MODEL_CALLS_SUM their sum, and the latest each a row.
export const modelCallsCollection = (session: string) => `model-calls/${session}`;
export const MODEL_CALLS_SUM = "sum";
// turnId names a session's n-th turn in its turns collection.
export const turnId = (n: bigint) => n.toString(16).padStart(16, "0");

export const decodeUnqueueResult = (data: Uint8Array) => fromBinary(API.queueRemove.output, data);
export const decodeArchiveResult = (data: Uint8Array) =>
  fromBinary(API.sessionArchiveReviewed.output, data);
export const decodeAgent = (data: Uint8Array): Agent => fromBinary(AgentSchema, data);
export const decodeMissingAgent = (data: Uint8Array): MissingAgent =>
  fromBinary(MissingAgentSchema, data);
export const decodeSessionCommands = (data: Uint8Array): SessionCommands =>
  fromBinary(SessionCommandsSchema, data);
export const decodeSession = (data: Uint8Array): Session => fromBinary(SessionSchema, data);
export const decodeCreatedSession = (data: Uint8Array): CreatedSession =>
  fromBinary(CreatedSessionSchema, data);
export const decodeProviderLimits = (data: Uint8Array): ProviderLimits =>
  fromBinary(ProviderLimitsSchema, data);
export const decodeProvider = (data: Uint8Array): Provider => fromBinary(ProviderSchema, data);
export const decodeItem = (data: Uint8Array): Item => fromBinary(ItemSchema, data);
export const decodeItems = (data: Uint8Array): Items => fromBinary(ItemsSchema, data);
// subagentBlob names what the subagent session's tool call call started did.
export const subagentBlob = (session: string, call: string) => `subagent/${session}/${call}`;
export const decodeRequest = (data: Uint8Array): Request => fromBinary(RequestSchema, data);
export const decodePrompt = (data: Uint8Array): Prompt => fromBinary(PromptSchema, data);
export const decodeDevice = (data: Uint8Array): Device => fromBinary(DeviceSchema, data);
export const decodeConnection = (data: Uint8Array): Connection =>
  fromBinary(ConnectionSchema, data);
export const decodeHttps = (data: Uint8Array): Https => fromBinary(HttpsSchema, data);
export const decodeLan = (data: Uint8Array): Lan => fromBinary(LanSchema, data);
export const decodePassword = (data: Uint8Array): Password => fromBinary(PasswordSchema, data);
export const decodePrices = (data: Uint8Array): Prices => fromBinary(PricesSchema, data);
export const decodeScratch = (data: Uint8Array): Scratch => fromBinary(ScratchSchema, data);
export const decodeTranscriptLoad = (data: Uint8Array): TranscriptLoad =>
  fromBinary(TranscriptLoadSchema, data);
export const decodeAgentProcess = (data: Uint8Array): AgentProcess =>
  fromBinary(AgentProcessSchema, data);
export const decodePairing = (data: Uint8Array): Pairing => fromBinary(PairingSchema, data);
export const decodeTurn = (data: Uint8Array): Turn => fromBinary(TurnSchema, data);
export const decodeModelCall = (data: Uint8Array): ModelCall => fromBinary(ModelCallSchema, data);
export const decodeModelCalls = (data: Uint8Array): ModelCalls =>
  fromBinary(ModelCallsSchema, data);
export const decodeSessionUsage = (data: Uint8Array): SessionUsage =>
  fromBinary(SessionUsageSchema, data);
export const decodeHourUsage = (data: Uint8Array): HourUsage => fromBinary(HourUsageSchema, data);
export const decodePastSession = (data: Uint8Array): PastSession =>
  fromBinary(PastSessionSchema, data);

// search finds, on the Node client is connected to, up to limit sessions
// whose messages mention text, the latest first. It fails with the Node's
// Failure, as "unavailable" where it keeps no index. A project, its
// directory, keeps to the sessions in it.
export async function search(
  client: Remote,
  text: string,
  limit = 0,
  project = "",
): Promise<SearchResults> {
  return query(client, API.sessionSearch, { text, limit, project });
}

// findFiles lists files under a session's directory, or under cwd, whose
// paths match text loosely, best first. It fails with the Node's Failure.
export async function findFiles(
  client: Pick<Remote, "query">,
  where: { sessionId: string } | { cwd: string },
  text: string,
  limit = 0,
): Promise<FoundFiles> {
  return query(client, API.fileFind, { ...where, text, limit });
}

// listProviderModels asks an endpoint, through the Node, for the models
// it lists for each dialect: with the key given, or else the one saved for
// provider id at its saved target, or none for a target taking none. It
// fails with the Node's Failure.
export async function listProviderModels(
  client: Pick<Remote, "query">,
  ask: { id: string; target: ProviderTarget; dialects: string[]; secret: string; noKey: boolean },
): Promise<ProviderModelList> {
  return query(client, API.providerModels, ask);
}

// listProviderCatalog lists the catalogued providers that serve a dialect
// the Node's agents, or those given, speak. It fails with the Node's
// Failure.
export async function listProviderCatalog(
  client: Pick<Remote, "query">,
  dialects: string[],
): Promise<ProviderCatalog> {
  return query(client, API.providerCatalog, { dialects });
}

// getProviderAdminUI asks whether the Node's active provider plugin serves
// a native configuration UI and, when available, returns a one-time entry
// path for opening it through the Node's authenticated reverse proxy.
export async function getProviderAdminUI(client: Pick<Remote, "query">): Promise<ProviderAdminUI> {
  return query(client, API.providerAdminUI, {});
}

// resolveProvider resolves a target for dialects as saving it would: where
// each goes, or what keeps it from resolving. It fails with the Node's
// Failure.
export async function resolveProvider(
  client: Pick<Remote, "query">,
  target: ProviderTarget,
  dialects: string[],
): Promise<ProviderResolution> {
  return query(client, API.providerResolve, { target, dialects });
}

// listDirectories lists the directories in path on the Node's machine, or in
// its home directory if path is empty. It fails with the Node's Failure.
export async function listDirectories(
  client: Remote,
  path: string,
  hidden = false,
): Promise<Directories> {
  return query(client, API.fileList, { path, hidden });
}

// readPath inspects a file or directory on the Node's machine.
export async function readPath(
  client: Pick<Remote, "query">,
  path: string,
  hidden = false,
): Promise<PathInfo> {
  return query(client, API.fileRead, { path, hidden });
}

// listWorktrees lists a repository's checkouts, main first; a directory
// outside a repository has none. It fails with the Node's Failure.
export async function listWorktrees(client: Remote, path: string): Promise<Worktrees> {
  return query(client, API.worktreeList, { path });
}

// readBranch asks which branch the checkout whose own directory is path is
// on: empty for none or a detached HEAD. It fails with the Node's Failure.
export async function readBranch(client: Pick<Remote, "query">, path: string): Promise<string> {
  return (await query(client, API.gitBranch, { path })).name;
}

// listChanges asks what a session's directory changed in git, in scope;
// with path, that file's diff alone.
export async function listChanges(
  client: Pick<Remote, "query">,
  sessionId: string,
  scope: ChangeScope,
  path = "",
): Promise<Changes> {
  return query(client, API.gitChanges, { sessionId, scope, path });
}

// addWorktree creates a linked checkout of the repository path is in, on
// a new branch (named by the Node when branch is empty) from path's HEAD
// or from the branch from. It fails with the Node's Failure.
export async function addWorktree(
  client: Pick<Remote, "command">,
  path: string,
  branch: string,
  start: { from?: string } = {},
): Promise<Checkout> {
  return command(client, API.worktreeAdd, { path, branch, ...start });
}

// openInvite opens a new invite, replacing any open one, and returns the
// links a new device pairs by opening.
export async function openInvite(client: Pick<Remote, "command">): Promise<Invite> {
  return command(client, API.deviceInvite, {});
}

// openHandoff opens a handoff invite to session, replacing any open one,
// and returns the links a phone opens to continue it there.
export async function openHandoff(
  client: Pick<Remote, "command">,
  session: string,
): Promise<Handoff> {
  return command(client, API.deviceHandoff, { session });
}

// setHttps changes how the Node serves other devices over HTTPS; an empty
// listen turns it off.
export async function setHttps(
  client: Pick<Remote, "command">,
  settings: { listen: string; certFile: string; keyFile: string },
): Promise<Https> {
  return command(client, API.nodeSetHttps, settings);
}

// getRelays reads the Node's registration URLs and current relay session states.
export async function getRelays(client: Pick<Remote, "query">): Promise<Relays> {
  return query(client, API.relayList);
}

// setRelays replaces the Node's external relay URLs; an empty list clears them.
export async function setRelays(client: Pick<Remote, "command">, urls: string[]): Promise<Relays> {
  return command(client, API.relaySet, { urls });
}

// connectCloudflare has the Node deploy the relay Worker with token, in
// the background, at place: on workers.dev alone with an empty host, or at
// a host in one of the account's zones too. A token reaching several
// accounts answers them instead, and without a place the Node answers the
// account's zones to choose from.
export async function connectCloudflare(
  client: Pick<Remote, "command">,
  token: string,
  account = "",
  place?: { zone: string; host: string },
): Promise<CloudflareConnect> {
  const args = toBinary(
    ConnectCloudflareSchema,
    create(ConnectCloudflareSchema, { token, account, placed: !!place, ...place }),
  );
  return fromBinary(
    CloudflareConnectSchema,
    await commandResult(client, declared(API.relayConnectCloudflare).name, args),
  );
}

// cancelCloudflare stops this Node's deploy under way, or clears its last
// deploy's failure.
export async function cancelCloudflare(client: Pick<Remote, "command">): Promise<Relays> {
  return command(client, API.relayCancelCloudflare);
}

// disconnectCloudflare drops this Node's Worker from the list and forgets
// its token, deleting the Worker too if deleteWorker.
export async function disconnectCloudflare(
  client: Pick<Remote, "command">,
  deleteWorker: boolean,
): Promise<Relays> {
  const args = toBinary(
    DisconnectCloudflareSchema,
    create(DisconnectCloudflareSchema, { deleteWorker }),
  );
  return fromBinary(
    RelaysSchema,
    await commandResult(client, declared(API.relayDisconnectCloudflare).name, args),
  );
}

// renameNetwork resolves once the Node has put the name in its roster.
export async function renameNetwork(client: Pick<Remote, "command">, name: string): Promise<void> {
  const args = toBinary(RenameNetworkSchema, create(RenameNetworkSchema, { name }));
  await commandResult(client, declared(API.networkRename).name, args);
}

// renameNode publishes the machine's name to the Network.
export async function renameNode(client: Pick<Remote, "command">, name: string): Promise<void> {
  await command(client, API.nodeRename, { name });
}

// setLan turns serving devices on the local network over plain HTTP on or
// off.
export async function setLan(client: Pick<Remote, "command">, enabled: boolean): Promise<Lan> {
  return command(client, API.nodeSetLan, { enabled });
}

// setLanApi lets the API answer plain HTTP from the local network, or
// stops it.
export async function setLanApi(client: Pick<Remote, "command">, enabled: boolean): Promise<Lan> {
  return command(client, API.nodeSetLanApi, { enabled });
}

// setPassword sets the Node's password, which lets a browser on its network
// in at once, or with "" takes it away.
export async function setPassword(
  client: Pick<Remote, "command">,
  password: string,
): Promise<Password> {
  return command(client, API.admissionSetPassword, { password });
}

// giveSecret gives the Node the values a secret request asks for, by field
// name, which it keeps in owner-only files and nowhere else; it resolves
// once they are written.
export async function giveSecret(
  client: Pick<Remote, "command">,
  requestId: string,
  values: Record<string, string>,
): Promise<void> {
  const args = toBinary(
    AnswerSecretSchema,
    create(AnswerSecretSchema, {
      requestId,
      values: Object.entries(values).map(([name, value]) => ({ name, value })),
    }),
  );
  await commandResult(client, declared(API.requestAnswerSecret).name, args);
}

// listEngines lists the Node's agents that answer bridges, each with the
// providers it can answer with.
export async function listEngines(client: Pick<Remote, "query">): Promise<Engine[]> {
  return (await query(client, API.bridgeEngines)).engines;
}

// openBridge is the id of the Node's bridge to agent engine on Node node, with
// that Node's provider engineProvider or the agent's own sign-in: the one
// it keeps, else a new one named name.
export async function openBridge(
  client: Pick<Remote, "command">,
  bridge: { node: string; engine: string; engineProvider: string; name: string },
): Promise<string> {
  return (await command(client, API.bridgeOpen, bridge)).provider;
}

// AppCommands submits the application's commands through a protocol client.
// SentFile is a file sent with a message: the blob the Node named it,
// its name, and where it sits in the message's text, as a byte offset into
// its UTF-8 (0, before the text).
export type SentFile = { blob: string; name: string; at?: number };

export class AppCommands {
  readonly #client: Pick<Remote, "command" | "writeBlob">;

  constructor(client: Pick<Remote, "command" | "writeBlob">) {
    this.#client = client;
  }

  // createSession starts a session in cwd, or in no project if cwd is
  // empty, at the agent's permission level and with its provider, model
  // and effort; empty ones are the agent's own. Its prompt, if any, goes
  // as its first message with files, made with it or not at all.
  createSession(
    id: string,
    title: string,
    cwd: string,
    agent: string,
    settings: {
      nativeTerminal?: boolean;
      terminalPrompt?: string;
      claudeAutoMemory?: string;
      exitPrivacy?: string;
      permission?: string;
      provider?: string;
      model?: string;
      effort?: string;
      parent?: string;
      prompt?: string;
    } = {},
    files: SentFile[] = [],
  ): Promise<CommandOutcome> {
    const session = { id, title, cwd, agent, ...settings };
    if (files.length === 0) return this.#send(API.sessionCreate, session);
    return this.#send(API.sessionCreateWithFiles, { session, attachments: files });
  }

  startFlow(
    id: string,
    title: string,
    cwd: string,
    prompts: string[],
    choices: { agent: string; permission: string; provider: string; model: string; effort: string },
    pauseBefore: number[],
  ): Promise<CommandOutcome> {
    return this.#send(API.sessionStartFlow, { id, title, cwd, prompts, pauseBefore, ...choices });
  }

  // continuePast starts session id from an agent's past session, which it
  // goes on with in place, or as a copy if fork.
  continuePast(id: string, from: string, fork: boolean, permission = ""): Promise<CommandOutcome> {
    return this.#send(API.sessionCreate, { id, from, fork, permission });
  }

  // viewPast opens session id on an agent's past session to read: it is
  // left out of the lists of conversations until a message is sent to it.
  viewPast(id: string, from: string): Promise<CommandOutcome> {
    return this.#send(API.sessionCreate, { id, from, view: true });
  }

  // forkSession starts session id as a copy of session from on the same
  // Node, kept through its item at, with the given settings.
  forkSession(
    id: string,
    from: string,
    at: string,
    settings: {
      permission?: string;
      provider?: string;
      model?: string;
      effort?: string;
      claudeAutoMemory?: string;
      exitPrivacy?: string;
    } = {},
  ): Promise<CommandOutcome> {
    return this.#send(API.sessionCreate, {
      id,
      copy: from,
      forkAt: at,
      ...settings,
    });
  }

  // refreshHistory asks the Node to read the agents' past sessions again.
  refreshHistory(): Promise<CommandOutcome> {
    return this.#send(API.projectRefreshHistory, {});
  }

  // updateSession changes one or more fields of a session atomically.
  updateSession(
    sessionId: string,
    fields: {
      title?: string;
      provider?: string;
      model?: string;
      effort?: string;
      permission?: string;
      claudeAutoMemory?: string;
      exitPrivacy?: string;
      permissionRevision?: bigint;
      router?: string;
    },
  ): Promise<CommandOutcome> {
    return this.#send(API.sessionUpdate, { sessionId, ...fields });
  }

  // setPermission changes a session's level; revision is the session's
  // permissionRevision the change is based on.
  setPermission(sessionId: string, level: string, revision: bigint): Promise<CommandOutcome> {
    return this.updateSession(sessionId, { permission: level, permissionRevision: revision });
  }

  rename(sessionId: string, title: string): Promise<CommandOutcome> {
    return this.updateSession(sessionId, { title });
  }

  // addProject adds a directory on the Node's machine as a project.
  addProject(path: string): Promise<CommandOutcome> {
    return this.#send(API.projectAdd, { path });
  }

  // removeProject hides a directory from the projects.
  removeProject(path: string): Promise<CommandOutcome> {
    return this.#send(API.projectRemove, { path });
  }

  // setPriceSource chooses where the Node reads the prices it estimates
  // spending with: "snapshot" or "models.dev".
  setPriceSource(source: string): Promise<CommandOutcome> {
    return this.#send(API.nodeSetPriceSource, { source });
  }

  // setScratch chooses the directory the Node makes the directories of
  // sessions in no project under, from now on.
  setScratch(path: string): Promise<CommandOutcome> {
    return this.#send(API.nodeSetScratch, { path });
  }

  // Older Nodes cannot check descendants before cancelling a turn.
  archiveLeaf(sessionId: string, cancelOnly = false): Promise<CommandOutcome> {
    return this.#send(API.sessionArchiveLeaf, { sessionId, cancelOnly });
  }

  archiveReviewed(sessionId: string, descendants: string[], cancelOnly = false) {
    return this.#send(API.sessionArchiveReviewed, { sessionId, descendants, cancelOnly });
  }

  // Listed descendants block archiving unless the caller includes idle ones.
  archive(sessionId: string, cascade = false): Promise<CommandOutcome> {
    return this.#send(API.sessionArchive, { sessionId, cascade });
  }

  // unarchive restores an archived session to the lists.
  unarchive(sessionId: string): Promise<CommandOutcome> {
    return this.#send(API.sessionUnarchive, { sessionId });
  }

  // setModel changes the provider, model and effort a session's next
  // turns use; empty is the agent's own.
  setModel(
    sessionId: string,
    choice: { provider: string; model: string; effort: string },
  ): Promise<CommandOutcome> {
    return this.updateSession(sessionId, choice);
  }

  // saveProvider adds a provider or changes one; an empty secret keeps the
  // one the Node has. models are by dialect.
  saveProvider(p: {
    id: string;
    name: string;
    kind: ProviderKind;
    target?: ProviderTarget;
    dialects: string[];
    secret: string;
    models: Record<string, string[]>;
    // local keeps it on this Node, not shared with the Network's others.
    local: boolean;
    // noKey saves a relay or local server that takes no key, secret empty.
    noKey: boolean;
    // agent names the agent owning a local agent account.
    agent?: string;
    movedFrom?: string;
    moveSource?: ProviderMoveSource;
  }): Promise<CommandOutcome> {
    const models = Object.fromEntries(
      Object.entries(p.models).map(([d, ids]) => [d, create(ModelIdsSchema, { ids })]),
    );
    return this.#send(API.providerSave, { ...p, models });
  }

  deleteProvider(
    id: string,
    expected: Pick<Provider, "updatedMs" | "keyVersion">,
  ): Promise<CommandOutcome> {
    return this.#send(API.providerDelete, { id, expected });
  }

  // setOwnConfiguration turns an agent's own configuration on or off for
  // its sessions: off, they run only through providers.
  setOwnConfiguration(agent: string, off: boolean): Promise<CommandOutcome> {
    return this.#send(API.agentSetOwn, { agent, off });
  }

  // setOwnProviderShown shows or hides one of an agent's own providers in
  // the model picker. The agent can still run it.
  setOwnProviderShown(agent: string, provider: string, show: boolean): Promise<CommandOutcome> {
    return this.#send(API.agentSetOwn, { agent, provider, show });
  }

  // revokeDevice unpairs the device with key and closes its connections.
  revokeDevice(key: string): Promise<CommandOutcome> {
    return this.#send(API.deviceRevoke, { key });
  }

  // keepDevice makes a temporary device one like any paired device.
  keepDevice(key: string): Promise<CommandOutcome> {
    return this.#send(API.deviceKeep, { key });
  }

  // renameDevice names a paired device anew, for the whole Network.
  renameDevice(key: string, name: string): Promise<CommandOutcome> {
    return this.#send(API.deviceRename, { key, name });
  }

  // answerPairing lets a waiting device in, or turns it away.
  answerPairing(id: string, allow: boolean): Promise<CommandOutcome> {
    return this.#send(API.pairingAnswer, { id, allow });
  }

  unwatch(sessionId: string, id: string): Promise<CommandOutcome> {
    return this.#send(API.sessionUnwatch, { sessionId, id });
  }

  // A decision accompanies the run in one command so the checked step
  // cannot be edited or run on another device between writes.
  unqueue(
    sessionId: string,
    id: bigint,
    run = false,
    decision?: { prompt: string; text: string },
  ): Promise<CommandOutcome> {
    return this.#send(API.queueRemove, { sessionId, id, run, ...(decision ? { decision } : {}) });
  }

  // editQueued changes a queued message's text, keeping its attachments.
  editQueued(sessionId: string, id: bigint, text: string): Promise<CommandOutcome> {
    return this.#send(API.queueEdit, { sessionId, id, text });
  }

  // reorderQueue gives the full new order of a session's queued messages.
  reorderQueue(sessionId: string, ids: bigint[]): Promise<CommandOutcome> {
    return this.#send(API.queueReorder, { sessionId, ids });
  }

  // send sends text, and the files named, as uploaded. With steer it goes
  // into the running turn, or first in the queue if the turn cannot take it.
  send(
    sessionId: string,
    text: string,
    attachments: SentFile[] = [],
    steer = false,
  ): Promise<CommandOutcome> {
    return this.#send(API.sessionSend, {
      sessionId,
      text,
      attachments,
      steer,
      // So its device shows it as sent until the Node shows it.
      sentId: newId(),
    });
  }

  // upload gives the Node a file to send, and resolves with the blob that
  // names it. The file is streamed, a chunk at a time, never read whole.
  upload(file: Blob | BlobStreamSource): Promise<string> {
    return this.#client.writeBlob("upload/", file);
  }

  // compact has the agent replace an idle session's context with a
  // summary of it.
  compact(sessionId: string): Promise<CommandOutcome> {
    return this.#send(API.sessionCompact, { sessionId });
  }

  cancel(sessionId: string): Promise<CommandOutcome> {
    return this.#send(API.turnCancel, { sessionId });
  }

  // stopSession ends a session's agent process, and the turn it runs;
  // startSession starts it again at rest. Only for agents that say "stops".
  stopSession(sessionId: string): Promise<CommandOutcome> {
    return this.#send(API.processStop, { sessionId });
  }

  startSession(sessionId: string): Promise<CommandOutcome> {
    return this.#send(API.processStart, { sessionId });
  }

  // rewind takes session sessionId back to before a message of its user's:
  // keeping its transcript through item at, nothing if empty, and marking
  // turn, the message's turn, and those after it rewound. When
  // expectedLastTurn is set, the Node rejects with "conflict" unless the
  // session's latest active turn still matches and no later non-failed turn
  // follows turn.
  rewind(
    sessionId: string,
    at: string,
    turn: string,
    expectedLastTurn = "",
  ): Promise<CommandOutcome> {
    return this.#send(API.sessionRewind, { sessionId, at, turn, expectedLastTurn });
  }

  // dismissTurn removes a failed, unrecorded turn from an idle session
  // without modifying its agent's transcript. When expectedLastTurn is set,
  // the Node rejects with "conflict" unless turn is still the latest active
  // turn with no external continuation.
  dismissTurn(sessionId: string, turn: string, expectedLastTurn = ""): Promise<CommandOutcome> {
    return this.#send(API.sessionDismissTurn, { sessionId, turn, expectedLastTurn });
  }

  // retry resumes now a session whose failed turn the Node will resume, or,
  // with drop, not at all.
  retry(sessionId: string, drop = false): Promise<CommandOutcome> {
    return this.#send(API.sessionRetry, { sessionId, drop });
  }

  // resumeAtReset goes on with a session whose last turn stopped at a
  // plan limit once the limit resets, saying text.
  resumeAtReset(sessionId: string, text: string): Promise<CommandOutcome> {
    return this.#send(API.sessionResumeAtReset, { sessionId, text });
  }

  // takeOver ends the process outside the Node running a session, so that
  // the Node runs it from then on.
  takeOver(sessionId: string): Promise<CommandOutcome> {
    return this.#send(API.sessionTakeOver, { sessionId });
  }

  answer(requestId: string, optionId: string, message = ""): Promise<CommandOutcome> {
    return this.#send(API.requestAnswer, { requestId, optionId, message });
  }

  // answerStart starts the session a request asks for with start, the
  // choice as the user left it; remember starts later ones without asking.
  answerStart(
    requestId: string,
    start: MessageInitShape<typeof StartChoiceSchema>,
    remember: boolean,
  ): Promise<CommandOutcome> {
    return this.#send(API.requestAnswer, {
      requestId,
      optionId: "start",
      start,
      remember,
    });
  }

  // answerQuestions answers every question of a request; no answers
  // decline them, with message saying why.
  answerQuestions(
    requestId: string,
    answers: { questionId: string; choices: string[]; text: string }[],
    message = "",
  ): Promise<CommandOutcome> {
    return this.#send(API.requestAnswer, { requestId, answers, message });
  }

  #send<M extends DescMethodUnary>(
    m: M,
    init?: MessageInitShape<M["input"]>,
  ): Promise<CommandOutcome> {
    return this.#client.command(declared(m).name, toBinary(m.input, create(m.input, init)));
  }
}

export { API, command, declared, query } from "./api.ts";
export * from "./browser.ts";
export * from "./command-output.ts";
export { DOMAIN } from "./domain.ts";
export {
  mergePairings,
  mergeRows,
  mergeSessions,
  type NodeIdentity,
  type NodeRow,
  type NodeRows,
  scopedId,
} from "./merge.ts";
export * from "./queue.ts";
export * from "./share-link.ts";
export * from "./shares.ts";
export * from "./start.ts";
export * from "./voice.ts";
export { WEB_APP } from "./webapp.ts";
export * from "./workspace-terminal.ts";
export { type PathEntry, type PathInfo, PathKind };

export const ADMISSION = "admission";
export const decodeAdmission = (data: Uint8Array): AdmissionSettings =>
  fromBinary(AdmissionSettingsSchema, data);
export async function configureAdmission(
  client: Pick<Remote, "command">,
  id: string,
  enabled: boolean,
  values: Uint8Array,
  secrets: Record<string, string>,
): Promise<AdmissionSettings> {
  const args = toBinary(
    ConfigureAdmissionSchema,
    create(ConfigureAdmissionSchema, { id, enabled, valuesJson: values, secrets }),
  );
  return fromBinary(
    AdmissionSettingsSchema,
    await commandResult(client, declared(API.admissionConfigure).name, args),
  );
}

export * from "./antigravity.ts";
export * from "./exits.ts";
export type { ProviderAdminUI } from "./gen/vandra/app/v1/provider_plugin_pb.ts";
export type { WatchView, WatchWake } from "./gen/vandra/app/v1/watch_pb.ts";
export * from "./messages.ts";
export * from "./plugins.ts";
export * from "./router.ts";
export * from "./tokens.ts";
