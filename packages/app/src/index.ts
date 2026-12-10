import type { BlobStreamSource, CommandOutcome, Remote } from "@bowl42/keywire/state";
import {
  create,
  type DescMessage,
  fromBinary,
  type MessageInitShape,
  toBinary,
} from "@bufbuild/protobuf";
import { commandResult } from "./command.ts";
import {
  AddProjectSchema,
  AddWorktreeSchema,
  type AdmissionSettings,
  AdmissionSettingsSchema,
  type Agent,
  type AgentProcess,
  AgentProcessSchema,
  AgentSchema,
  AnswerPairingSchema,
  AnswerRequestSchema,
  AnswerSecretSchema,
  ArchiveSessionSchema,
  BranchSchema,
  CancelCloudflareSchema,
  CancelTurnSchema,
  type ChangeScope,
  type Changes,
  ChangesSchema,
  type Checkout,
  CheckoutSchema,
  type CloudflareConnect,
  CloudflareConnectSchema,
  CompactSessionSchema,
  ConfigureAdmissionSchema,
  ConnectCloudflareSchema,
  type Connection,
  ConnectionSchema,
  type CreatedSession,
  CreatedSessionSchema,
  CreateSessionSchema,
  DeleteProviderSchema,
  type Device,
  DeviceSchema,
  type Directories,
  DirectoriesSchema,
  DisconnectCloudflareSchema,
  EditQueuedSchema,
  FindFilesSchema,
  type FoundFiles,
  FoundFilesSchema,
  GetRelaysSchema,
  type Handoff,
  HandoffSchema,
  type HourUsage,
  HourUsageSchema,
  type Https,
  HttpsSchema,
  type Invite,
  InviteSchema,
  type Item,
  ItemSchema,
  type Items,
  ItemsSchema,
  KeepDeviceSchema,
  type Lan,
  LanSchema,
  ListChangesSchema,
  ListDirectoriesSchema,
  ListProviderCatalogSchema,
  ListProviderModelsSchema,
  ListWorktreesSchema,
  type MissingAgent,
  MissingAgentSchema,
  type ModelCall,
  ModelCallSchema,
  type ModelCalls,
  ModelCallsSchema,
  ModelIdsSchema,
  OpenHandoffSchema,
  OpenInviteSchema,
  type Pairing,
  PairingSchema,
  type Password,
  PasswordSchema,
  type PastSession,
  PastSessionSchema,
  type Prices,
  PricesSchema,
  type Provider,
  type ProviderCatalog,
  ProviderCatalogSchema,
  type ProviderKind,
  type ProviderLimits,
  ProviderLimitsSchema,
  type ProviderModelList,
  ProviderModelListSchema,
  type ProviderMoveSource,
  type ProviderResolution,
  ProviderResolutionSchema,
  ProviderSchema,
  type ProviderTarget,
  ReadBranchSchema,
  ReadLimitsSchema,
  RefreshHistorySchema,
  type Relays,
  RelaysSchema,
  RemoveProjectSchema,
  RenameDeviceSchema,
  RenameNetworkSchema,
  ReorderQueueSchema,
  type Request,
  RequestSchema,
  ResolveProviderSchema,
  ResumeAtResetSchema,
  RetrySessionSchema,
  RevokeDeviceSchema,
  RewindSessionSchema,
  SaveProviderSchema,
  type Scratch,
  ScratchSchema,
  type SearchResults,
  SearchResultsSchema,
  SearchSchema,
  SendMessageSchema,
  type Session,
  type SessionCommands,
  SessionCommandsSchema,
  SessionSchema,
  type SessionUsage,
  SessionUsageSchema,
  SetAgentOwnSchema,
  SetHttpsSchema,
  SetLanSchema,
  SetPasswordSchema,
  SetPriceSourceSchema,
  SetRelaysSchema,
  SetScratchSchema,
  type StartChoiceSchema,
  StartSessionSchema,
  StopSessionSchema,
  TakeOverSchema,
  type TranscriptLoad,
  TranscriptLoadSchema,
  type Turn,
  TurnSchema,
  UnarchiveSessionSchema,
  UnqueueSchema,
  UpdateSessionSchema,
  type Worktrees,
  WorktreesSchema,
} from "./gen/vandra/app/v1/app_pb.ts";
import {
  BridgeOpenedSchema,
  type Engine,
  EnginesSchema,
  ListEnginesSchema,
  OpenBridgeSchema,
} from "./gen/vandra/app/v1/bridge_pb.ts";
import { newId } from "./uri.ts";

export * from "./agents.ts";
export * from "./child-defaults.ts";
export * from "./compat.ts";
export * from "./events.ts";
export * from "./gen/vandra/app/v1/app_pb.ts";
export { type Engine, type EngineProvider, EngineSchema } from "./gen/vandra/app/v1/bridge_pb.ts";
export { type RelaySource, RelaySourceKind } from "./gen/vandra/app/v1/relay_sync_pb.ts";
export * from "./links.ts";
export * from "./live.ts";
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
    "agent.refreshLimits",
    toBinary(ReadLimitsSchema, create(ReadLimitsSchema, {})),
  );
export const SESSIONS = "sessions";
export const REQUESTS = "requests";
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
// usageId names a session's row in USAGE.
export const usageId = (agent: string, native: string) => `${agent}:${native}`;
export const transcriptLog = (session: string) => `transcript/${session}`;
// liveCollection holds whole the items being written, for a Node that
// keeps no live log.
export const liveCollection = (session: string) => `live/${session}`;
export const turnsCollection = (session: string) => `turns/${session}`;
// modelCallsCollection holds a session's requests to its model: row
// MODEL_CALLS_SUM their sum, and the latest each a row.
export const modelCallsCollection = (session: string) => `model-calls/${session}`;
export const MODEL_CALLS_SUM = "sum";
// turnId names a session's n-th turn in its turns collection.
export const turnId = (n: bigint) => n.toString(16).padStart(16, "0");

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
  const args = toBinary(SearchSchema, create(SearchSchema, { text, limit, project }));
  return fromBinary(SearchResultsSchema, await client.query("session.search", args));
}

// findFiles lists files under a session's directory, or under cwd, whose
// paths match text loosely, best first. It fails with the Node's Failure.
export async function findFiles(
  client: Pick<Remote, "query">,
  where: { sessionId: string } | { cwd: string },
  text: string,
  limit = 0,
): Promise<FoundFiles> {
  const args = toBinary(FindFilesSchema, create(FindFilesSchema, { ...where, text, limit }));
  return fromBinary(FoundFilesSchema, await client.query("file.find", args));
}

// listProviderModels asks an endpoint, through the Node, for the models
// it lists for each dialect: with the key given, or else the one saved for
// provider id at its saved target, or none for a target taking none. It
// fails with the Node's Failure.
export async function listProviderModels(
  client: Pick<Remote, "query">,
  ask: { id: string; target: ProviderTarget; dialects: string[]; secret: string; noKey: boolean },
): Promise<ProviderModelList> {
  const args = toBinary(ListProviderModelsSchema, create(ListProviderModelsSchema, ask));
  return fromBinary(ProviderModelListSchema, await client.query("provider.models", args));
}

// listProviderCatalog lists the catalogued providers that serve a dialect
// the Node's agents, or those given, speak. It fails with the Node's
// Failure.
export async function listProviderCatalog(
  client: Pick<Remote, "query">,
  dialects: string[],
): Promise<ProviderCatalog> {
  const args = toBinary(ListProviderCatalogSchema, create(ListProviderCatalogSchema, { dialects }));
  return fromBinary(ProviderCatalogSchema, await client.query("provider.catalog", args));
}

// resolveProvider resolves a target for dialects as saving it would: where
// each goes, or what keeps it from resolving. It fails with the Node's
// Failure.
export async function resolveProvider(
  client: Pick<Remote, "query">,
  target: ProviderTarget,
  dialects: string[],
): Promise<ProviderResolution> {
  const args = toBinary(ResolveProviderSchema, create(ResolveProviderSchema, { target, dialects }));
  return fromBinary(ProviderResolutionSchema, await client.query("provider.resolve", args));
}

// listDirectories lists the directories in path on the Node's machine, or in
// its home directory if path is empty. It fails with the Node's Failure.
export async function listDirectories(
  client: Remote,
  path: string,
  hidden = false,
): Promise<Directories> {
  const args = toBinary(ListDirectoriesSchema, create(ListDirectoriesSchema, { path, hidden }));
  return fromBinary(DirectoriesSchema, await client.query("file.list", args));
}

// listWorktrees lists a repository's checkouts, main first; a directory
// outside a repository has none. It fails with the Node's Failure.
export async function listWorktrees(client: Remote, path: string): Promise<Worktrees> {
  const args = toBinary(ListWorktreesSchema, create(ListWorktreesSchema, { path }));
  return fromBinary(WorktreesSchema, await client.query("worktree.list", args));
}

// readBranch asks which branch the checkout whose own directory is path is
// on: empty for none or a detached HEAD. It fails with the Node's Failure.
export async function readBranch(client: Pick<Remote, "query">, path: string): Promise<string> {
  const args = toBinary(ReadBranchSchema, create(ReadBranchSchema, { path }));
  return fromBinary(BranchSchema, await client.query("git.branch", args)).name;
}

// listChanges asks what a session's directory changed in git, in scope;
// with path, that file's diff alone.
export async function listChanges(
  client: Pick<Remote, "query">,
  sessionId: string,
  scope: ChangeScope,
  path = "",
): Promise<Changes> {
  const args = toBinary(ListChangesSchema, create(ListChangesSchema, { sessionId, scope, path }));
  return fromBinary(ChangesSchema, await client.query("git.changes", args));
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
  const args = toBinary(AddWorktreeSchema, create(AddWorktreeSchema, { path, branch, ...start }));
  return fromBinary(CheckoutSchema, await commandResult(client, "worktree.add", args));
}

// openInvite opens a new invite, replacing any open one, and returns the
// links a new device pairs by opening.
export async function openInvite(client: Pick<Remote, "command">): Promise<Invite> {
  const args = toBinary(OpenInviteSchema, create(OpenInviteSchema, {}));
  return fromBinary(InviteSchema, await commandResult(client, "device.invite", args));
}

// openHandoff opens a handoff invite to session, replacing any open one,
// and returns the links a phone opens to continue it there.
export async function openHandoff(
  client: Pick<Remote, "command">,
  session: string,
): Promise<Handoff> {
  const args = toBinary(OpenHandoffSchema, create(OpenHandoffSchema, { session }));
  return fromBinary(HandoffSchema, await commandResult(client, "device.handoff", args));
}

// setHttps changes how the Node serves other devices over HTTPS; an empty
// listen turns it off.
export async function setHttps(
  client: Pick<Remote, "command">,
  settings: { listen: string; certFile: string; keyFile: string },
): Promise<Https> {
  const args = toBinary(SetHttpsSchema, create(SetHttpsSchema, settings));
  return fromBinary(HttpsSchema, await commandResult(client, "node.setHttps", args));
}

// getRelays reads the Node's registration URLs and current relay session states.
export async function getRelays(client: Pick<Remote, "query">): Promise<Relays> {
  const args = toBinary(GetRelaysSchema, create(GetRelaysSchema));
  return fromBinary(RelaysSchema, await client.query("relay.list", args));
}

// setRelays replaces the Node's external relay URLs; an empty list clears them.
export async function setRelays(client: Pick<Remote, "command">, urls: string[]): Promise<Relays> {
  const args = toBinary(SetRelaysSchema, create(SetRelaysSchema, { urls }));
  return fromBinary(RelaysSchema, await commandResult(client, "relay.set", args));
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
    await commandResult(client, "relay.connectCloudflare", args),
  );
}

// cancelCloudflare stops this Node's deploy under way, or clears its last
// deploy's failure.
export async function cancelCloudflare(client: Pick<Remote, "command">): Promise<Relays> {
  const args = toBinary(CancelCloudflareSchema, create(CancelCloudflareSchema));
  return fromBinary(RelaysSchema, await commandResult(client, "relay.cancelCloudflare", args));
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
  return fromBinary(RelaysSchema, await commandResult(client, "relay.disconnectCloudflare", args));
}

// renameNetwork resolves once the Node has put the name in its roster.
export async function renameNetwork(client: Pick<Remote, "command">, name: string): Promise<void> {
  const args = toBinary(RenameNetworkSchema, create(RenameNetworkSchema, { name }));
  await commandResult(client, "network.rename", args);
}

// setLan turns serving devices on the local network over plain HTTP on or
// off.
export async function setLan(client: Pick<Remote, "command">, enabled: boolean): Promise<Lan> {
  const args = toBinary(SetLanSchema, create(SetLanSchema, { enabled }));
  return fromBinary(LanSchema, await commandResult(client, "node.setLan", args));
}

// setPassword sets the Node's password, which lets a browser on its network
// in at once, or with "" takes it away.
export async function setPassword(
  client: Pick<Remote, "command">,
  password: string,
): Promise<Password> {
  const args = toBinary(SetPasswordSchema, create(SetPasswordSchema, { password }));
  return fromBinary(PasswordSchema, await commandResult(client, "admission.setPassword", args));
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
  await commandResult(client, "request.answerSecret", args);
}

// listEngines lists the Node's agents that answer bridges, each with the
// providers it can answer with.
export async function listEngines(client: Pick<Remote, "query">): Promise<Engine[]> {
  const args = toBinary(ListEnginesSchema, create(ListEnginesSchema));
  return fromBinary(EnginesSchema, await client.query("bridge.engines", args)).engines;
}

// openBridge is the id of the Node's bridge to agent engine on Node node, with
// that Node's provider engineProvider or the agent's own sign-in: the one
// it keeps, else a new one named name.
export async function openBridge(
  client: Pick<Remote, "command">,
  bridge: { node: string; engine: string; engineProvider: string; name: string },
): Promise<string> {
  const args = toBinary(OpenBridgeSchema, create(OpenBridgeSchema, bridge));
  return fromBinary(BridgeOpenedSchema, await commandResult(client, "bridge.open", args)).provider;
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
  // and effort; empty ones are the agent's own.
  createSession(
    id: string,
    title: string,
    cwd: string,
    agent: string,
    settings: {
      nativeTerminal?: boolean;
      terminalPrompt?: string;
      permission?: string;
      provider?: string;
      model?: string;
      effort?: string;
      parent?: string;
      prompt?: string;
    } = {},
  ): Promise<CommandOutcome> {
    return this.#send("session.create", CreateSessionSchema, {
      id,
      title,
      cwd,
      agent,
      ...settings,
    });
  }

  // continuePast starts session id from an agent's past session, which it
  // goes on with in place, or as a copy if fork.
  continuePast(id: string, from: string, fork: boolean, permission = ""): Promise<CommandOutcome> {
    return this.#send("session.create", CreateSessionSchema, { id, from, fork, permission });
  }

  // viewPast opens session id on an agent's past session to read: it is
  // left out of the lists of conversations until a message is sent to it.
  viewPast(id: string, from: string): Promise<CommandOutcome> {
    return this.#send("session.create", CreateSessionSchema, { id, from, view: true });
  }

  // forkSession starts session id as a copy of session from on the same
  // Node, kept through its item at, with the given settings.
  forkSession(
    id: string,
    from: string,
    at: string,
    settings: { permission?: string; provider?: string; model?: string; effort?: string } = {},
  ): Promise<CommandOutcome> {
    return this.#send("session.create", CreateSessionSchema, {
      id,
      copy: from,
      forkAt: at,
      ...settings,
    });
  }

  // refreshHistory asks the Node to read the agents' past sessions again.
  refreshHistory(): Promise<CommandOutcome> {
    return this.#send("project.refreshHistory", RefreshHistorySchema, {});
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
      permissionRevision?: bigint;
      router?: string;
    },
  ): Promise<CommandOutcome> {
    return this.#send("session.update", UpdateSessionSchema, { sessionId, ...fields });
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
    return this.#send("project.add", AddProjectSchema, { path });
  }

  // removeProject hides a directory from the projects.
  removeProject(path: string): Promise<CommandOutcome> {
    return this.#send("project.remove", RemoveProjectSchema, { path });
  }

  // setPriceSource chooses where the Node reads the prices it estimates
  // spending with: "snapshot" or "models.dev".
  setPriceSource(source: string): Promise<CommandOutcome> {
    return this.#send("node.setPriceSource", SetPriceSourceSchema, { source });
  }

  // setScratch chooses the directory the Node makes the directories of
  // sessions in no project under, from now on.
  setScratch(path: string): Promise<CommandOutcome> {
    return this.#send("node.setScratch", SetScratchSchema, { path });
  }

  // archive takes a session, and those it started, out of the lists; its
  // agent's past session stands for it until a message is sent to it.
  archive(sessionId: string): Promise<CommandOutcome> {
    return this.#send("session.archive", ArchiveSessionSchema, { sessionId });
  }

  // unarchive restores an archived session to the lists.
  unarchive(sessionId: string): Promise<CommandOutcome> {
    return this.#send("session.unarchive", UnarchiveSessionSchema, { sessionId });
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
    movedFrom?: string;
    moveSource?: ProviderMoveSource;
  }): Promise<CommandOutcome> {
    const models = Object.fromEntries(
      Object.entries(p.models).map(([d, ids]) => [d, create(ModelIdsSchema, { ids })]),
    );
    return this.#send("provider.save", SaveProviderSchema, { ...p, models });
  }

  deleteProvider(
    id: string,
    expected: Pick<Provider, "updatedMs" | "keyVersion">,
  ): Promise<CommandOutcome> {
    return this.#send("provider.delete", DeleteProviderSchema, { id, expected });
  }

  // setOwnConfiguration turns an agent's own configuration on or off for
  // its sessions: off, they run only through providers.
  setOwnConfiguration(agent: string, off: boolean): Promise<CommandOutcome> {
    return this.#send("agent.setOwn", SetAgentOwnSchema, { agent, off });
  }

  // setOwnProviderShown shows or hides one of an agent's own providers in
  // the model picker. The agent can still run it.
  setOwnProviderShown(agent: string, provider: string, show: boolean): Promise<CommandOutcome> {
    return this.#send("agent.setOwn", SetAgentOwnSchema, { agent, provider, show });
  }

  // revokeDevice unpairs the device with key and closes its connections.
  revokeDevice(key: string): Promise<CommandOutcome> {
    return this.#send("device.revoke", RevokeDeviceSchema, { key });
  }

  // keepDevice makes a temporary device one like any paired device.
  keepDevice(key: string): Promise<CommandOutcome> {
    return this.#send("device.keep", KeepDeviceSchema, { key });
  }

  // renameDevice names a paired device anew, for the whole Network.
  renameDevice(key: string, name: string): Promise<CommandOutcome> {
    return this.#send("device.rename", RenameDeviceSchema, { key, name });
  }

  // answerPairing lets a waiting device in, or turns it away.
  answerPairing(id: string, allow: boolean): Promise<CommandOutcome> {
    return this.#send("pairing.answer", AnswerPairingSchema, { id, allow });
  }

  // unqueue drops a message queued in a session, or with run sends it
  // now, which needs the session idle.
  unqueue(sessionId: string, id: bigint, run = false): Promise<CommandOutcome> {
    return this.#send("queue.remove", UnqueueSchema, { sessionId, id, run });
  }

  // editQueued changes a queued message's text, keeping its attachments.
  editQueued(sessionId: string, id: bigint, text: string): Promise<CommandOutcome> {
    return this.#send("queue.edit", EditQueuedSchema, { sessionId, id, text });
  }

  // reorderQueue gives the full new order of a session's queued messages.
  reorderQueue(sessionId: string, ids: bigint[]): Promise<CommandOutcome> {
    return this.#send("queue.reorder", ReorderQueueSchema, { sessionId, ids });
  }

  // send sends text, and the files named, as uploaded. With steer it goes
  // into the running turn, or first in the queue if the turn cannot take it.
  send(
    sessionId: string,
    text: string,
    attachments: SentFile[] = [],
    steer = false,
  ): Promise<CommandOutcome> {
    return this.#send("session.send", SendMessageSchema, {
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
    return this.#send("session.compact", CompactSessionSchema, { sessionId });
  }

  cancel(sessionId: string): Promise<CommandOutcome> {
    return this.#send("turn.cancel", CancelTurnSchema, { sessionId });
  }

  // stopSession ends a session's agent process, and the turn it runs;
  // startSession starts it again at rest. Only for agents that say "stops".
  stopSession(sessionId: string): Promise<CommandOutcome> {
    return this.#send("process.stop", StopSessionSchema, { sessionId });
  }

  startSession(sessionId: string): Promise<CommandOutcome> {
    return this.#send("process.start", StartSessionSchema, { sessionId });
  }

  // rewind takes session sessionId back to before a message of its user's:
  // keeping its transcript through item at, nothing if empty, and marking
  // turn, the message's turn, and those after it rewound.
  rewind(sessionId: string, at: string, turn: string): Promise<CommandOutcome> {
    return this.#send("session.rewind", RewindSessionSchema, { sessionId, at, turn });
  }

  // retry resumes now a session whose failed turn the Node will resume, or,
  // with drop, not at all.
  retry(sessionId: string, drop = false): Promise<CommandOutcome> {
    return this.#send("session.retry", RetrySessionSchema, { sessionId, drop });
  }

  // resumeAtReset goes on with a session whose last turn stopped at a
  // plan limit once the limit resets, saying text.
  resumeAtReset(sessionId: string, text: string): Promise<CommandOutcome> {
    return this.#send("session.resumeAtReset", ResumeAtResetSchema, { sessionId, text });
  }

  // takeOver ends the process outside the Node running a session, so that
  // the Node runs it from then on.
  takeOver(sessionId: string): Promise<CommandOutcome> {
    return this.#send("session.takeOver", TakeOverSchema, { sessionId });
  }

  answer(requestId: string, optionId: string, message = ""): Promise<CommandOutcome> {
    return this.#send("request.answer", AnswerRequestSchema, { requestId, optionId, message });
  }

  // answerStart starts the session a request asks for with start, the
  // choice as the user left it; remember starts later ones without asking.
  answerStart(
    requestId: string,
    start: MessageInitShape<typeof StartChoiceSchema>,
    remember: boolean,
  ): Promise<CommandOutcome> {
    return this.#send("request.answer", AnswerRequestSchema, {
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
    return this.#send("request.answer", AnswerRequestSchema, { requestId, answers, message });
  }

  #send<T extends DescMessage>(
    name: string,
    schema: T,
    init: MessageInitShape<T>,
  ): Promise<CommandOutcome> {
    return this.#client.command(name, toBinary(schema, create(schema, init)));
  }
}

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
    await commandResult(client, "admission.configure", args),
  );
}

export * from "./antigravity.ts";
export * from "./exits.ts";
export * from "./messages.ts";
export * from "./router.ts";
