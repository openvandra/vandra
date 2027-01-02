import { fromBinary } from "@bufbuild/protobuf";
import { Failure, type Remote, Stopped } from "@openvandra/keywire/state";
import {
  ADMISSION,
  AGENT_CATALOG,
  AGENT_CONFIGS,
  AGENT_INSTALLATIONS,
  AGENT_OPERATIONS,
  AGENTS,
  AnswerRequestSchema,
  API,
  browserCollection,
  CHILD_DEFAULTS,
  DEVICES,
  declared,
  EXIT_GRANTS,
  EXIT_PARTICIPATION,
  EXITS,
  HTTPS,
  LAN,
  MethodKind,
  PAIRINGS,
  PASSWORD,
  PRICES,
  PROJECT_CHILD_DEFAULTS,
  PROJECTS,
  PROVIDERS,
  ROUTER_SETTINGS,
  ROUTERS,
  SCRATCH,
  SHARED,
  SHARES,
  START_SETTINGS,
  UPDATE,
  VOICE,
} from "@vandra/app";
import { nameOf, ServedInterface } from "./interface.ts";
import { captureSyncCommandId, linkCommandSignal, markGuardedCommand } from "./timeout.ts";

// A Node of another version may still carry out a setting whose name it kept
// while the page shows a value nsh could not read, or take it for something
// else. A guarded Remote judges each setting write operation independently
// against the Node's own declarations for that operation and the collections
// and queries its page depends on.
//
// Link-binding boundary (keywire public API): before every setting write, the
// guard checks the current link with nextLink(abortedSignal) and linkIs(),
// re-probes if the link changed, and calls command()/openChannel() with no
// await after deciding. When remote.watch reports "waiting" or "closed",
// in-flight guarded calls are aborted so unsent commands are withdrawn from
// keywire's Outbox. Remaining narrow windows: if keywire silently adopts a new
// link while state stays "connected" (so remote.watch does not fire) in the
// instant after #admitForLink decides and before wire dispatch, command() (in
// Outbox.start) or openChannel() can dispatch on the new link before the next
// write observes linkIs() changed. If write-semantic queries are ever added to
// SETTING_OPS, remote.query will need the same #trackAbort hook.

export const MISMATCH =
  "This Vandra's version doesn't match nsh. Settings can't be changed here for now.";
export const UNCONFIRMED =
  "nsh has not confirmed this Vandra's version yet, so nothing was changed. Try again once connected.";

// Writes says whether a Node's settings (or a page's subset) may be written:
// "checking" until it answers, "refused" when it serves another interface or
// did not say which.
export type Writes = "checking" | "allowed" | "refused";

const PROBE = nameOf(API.apiCatalogue);
const PROBE_MS = 20_000;
const RETRY_MS = 5_000;
const MAX_LINK_RETRIES = 3;

const REQUEST_ANSWER = nameOf(API.requestAnswer);

// OPEN goes to any Node: conversations, and what they are held in. Any other
// command or channel is judged per operation below; request.answer is open
// only when remember is false (remember=true writes start-settings).
const OPEN = new Set(
  [
    API.sessionCreate,
    API.sessionCreateWithFiles,
    API.sessionStartFlow,
    API.sessionSend,
    API.sessionUpdate,
    API.sessionCompact,
    API.sessionArchive,
    API.sessionArchiveLeaf,
    API.sessionArchiveReviewed,
    API.sessionUnarchive,
    API.sessionRewind,
    API.sessionRetry,
    API.sessionResumeAtReset,
    API.sessionTakeOver,
    API.turnCancel,
    API.queueRemove,
    API.queueEdit,
    API.queueReorder,
    API.processStart,
    API.processStop,
    API.requestAnswerSecret,
    API.promptAnswer,
    API.filePrepare,
    API.projectAdd,
    API.projectRefreshHistory,
    API.worktreeAdd,
    API.commandStop,
    API.commandOutput,
    API.terminalView,
    API.voiceDictate,
    API.browserView,
    API.browserOpen,
    API.browserAct,
    API.browserSelection,
    API.browserCheck,
  ].map(nameOf),
);

// Queries that mutate state or are Node-to-Node write notifications are
// explicitly excluded from the read-only query allowlist.
const WRITE_QUERIES = new Set(
  [
    API.pluginOp,
    API.pluginForwardOp,
    API.providerAdminUI,
    API.providerCleanup,
    API.sessionAct,
    API.sessionArchiveAct,
    API.consensusRecv,
    API.antigravityChanged,
    API.childDefaultsChanged,
    API.cloudflareChanged,
    API.providerChanged,
    API.relayChanged,
    API.routerChanged,
    API.tokenChanged,
    API.voiceChanged,
  ].map(nameOf),
);

const READ_QUERIES = new Set(
  Object.values(API)
    .map(declared)
    .filter((m) => m.kind === MethodKind.QUERY && !WRITE_QUERIES.has(m.name))
    .map((m) => m.name),
);

// A setting write's dependency entry: its own method, plus the surfaces and
// queries its page reads to display current state and assemble the write.
// Whole-object overwrites refuse extra fields/enums on the Node.
export type SettingDependency = {
  readonly overwrite: boolean;
  readonly surfaces: readonly string[];
  readonly queries: readonly string[];
};

const op = (
  method: Parameters<typeof nameOf>[0],
  dep: SettingDependency,
): readonly [string, SettingDependency] => [nameOf(method), dep];

const assistantSettings = {
  overwrite: false,
  surfaces: [AGENT_CATALOG, AGENT_CONFIGS, AGENT_INSTALLATIONS, AGENT_OPERATIONS, AGENTS],
  queries: [],
};

export const SETTING_OPS: ReadonlyMap<string, SettingDependency> = new Map([
  op(API.relaySet, { overwrite: true, surfaces: [], queries: [nameOf(API.relayList)] }),
  op(API.nodeSetHttps, { overwrite: true, surfaces: [HTTPS], queries: [] }),
  op(API.nodeSetLan, { overwrite: false, surfaces: [LAN], queries: [] }),
  op(API.admissionSetPassword, { overwrite: false, surfaces: [PASSWORD], queries: [] }),
  op(API.admissionConfigure, { overwrite: true, surfaces: [ADMISSION, PASSWORD], queries: [] }),
  op(API.networkRename, { overwrite: false, surfaces: [], queries: [] }),
  op(API.nodeCheckUpdate, { overwrite: false, surfaces: [UPDATE], queries: [] }),
  op(API.nodeSetUpdate, { overwrite: false, surfaces: [UPDATE], queries: [] }),
  op(API.nodeInstallUpdate, { overwrite: false, surfaces: [UPDATE], queries: [] }),
  op(API.nodeSetScratch, { overwrite: false, surfaces: [SCRATCH], queries: [] }),
  op(API.nodeSetPriceSource, { overwrite: false, surfaces: [PRICES], queries: [] }),
  op(API.projectRemove, { overwrite: false, surfaces: [PROJECTS], queries: [] }),
  op(API.deviceInvite, {
    overwrite: false,
    surfaces: [PAIRINGS],
    queries: [nameOf(API.relayList)],
  }),
  op(API.pairingAnswer, { overwrite: false, surfaces: [PAIRINGS], queries: [] }),
  op(API.deviceRename, { overwrite: false, surfaces: [DEVICES], queries: [] }),
  op(API.deviceKeep, { overwrite: false, surfaces: [DEVICES], queries: [] }),
  op(API.deviceRevoke, { overwrite: false, surfaces: [DEVICES], queries: [] }),
  op(API.agentAdd, assistantSettings),
  op(API.agentInstall, assistantSettings),
  op(API.agentUpdate, assistantSettings),
  op(API.agentRefresh, assistantSettings),
  op(API.agentSetOwn, { overwrite: false, surfaces: [AGENTS], queries: [] }),
  op(API.providerSave, {
    overwrite: true,
    surfaces: [PROVIDERS, AGENTS],
    queries: [nameOf(API.providerCatalog), nameOf(API.providerResolve), nameOf(API.providerModels)],
  }),
  op(API.providerAdminUI, { overwrite: false, surfaces: [], queries: [] }),
  op(API.providerSignIn, { overwrite: false, surfaces: [PROVIDERS, AGENTS], queries: [] }),
  op(API.providerDelete, { overwrite: false, surfaces: [PROVIDERS, AGENTS], queries: [] }),
  op(API.childDefaultsSave, {
    overwrite: true,
    surfaces: [CHILD_DEFAULTS, AGENTS, PROVIDERS],
    queries: [],
  }),
  op(API.projectSetChildDefaults, {
    overwrite: true,
    surfaces: [PROJECT_CHILD_DEFAULTS, CHILD_DEFAULTS, PROJECTS, AGENTS, PROVIDERS],
    queries: [],
  }),
  op(API.voiceSave, { overwrite: true, surfaces: [VOICE], queries: [] }),
  op(API.voiceRemove, { overwrite: false, surfaces: [VOICE], queries: [] }),
  op(API.bridgeOpen, {
    overwrite: false,
    surfaces: [PROVIDERS],
    queries: [nameOf(API.bridgeEngines)],
  }),
  op(API.exitAdd, { overwrite: false, surfaces: [EXITS], queries: [nameOf(API.exitStatus)] }),
  op(API.exitRemove, { overwrite: false, surfaces: [EXITS], queries: [nameOf(API.exitStatus)] }),
  op(API.exitOffer, {
    overwrite: false,
    surfaces: [EXIT_GRANTS, EXIT_PARTICIPATION],
    queries: [nameOf(API.exitHostEngines)],
  }),
  op(API.exitRevoke, {
    overwrite: false,
    surfaces: [EXIT_GRANTS, EXIT_PARTICIPATION],
    queries: [nameOf(API.exitHostEngines)],
  }),
  op(API.exitSetParticipation, {
    overwrite: false,
    surfaces: [EXIT_GRANTS, EXIT_PARTICIPATION],
    queries: [nameOf(API.exitHostEngines)],
  }),
  op(API.shareInvite, { overwrite: false, surfaces: [SHARES], queries: [nameOf(API.relayList)] }),
  op(API.shareRevoke, { overwrite: false, surfaces: [SHARES], queries: [] }),
  op(API.shareJoin, { overwrite: false, surfaces: [SHARED], queries: [] }),
  op(API.shareLeave, { overwrite: false, surfaces: [SHARED], queries: [] }),
  op(API.browserDownload, { overwrite: false, surfaces: [browserCollection], queries: [] }),
  op(API.routerSave, { overwrite: true, surfaces: [ROUTERS, ROUTER_SETTINGS], queries: [] }),
  op(API.requestAnswer, { overwrite: false, surfaces: [START_SETTINGS], queries: [] }),
  op(API.pluginConfigure, {
    overwrite: false,
    surfaces: [],
    queries: [nameOf(API.pluginList), nameOf(API.pluginInfo)],
  }),
  op(API.pluginEnable, { overwrite: false, surfaces: [], queries: [] }),
  op(API.pluginDisable, { overwrite: false, surfaces: [], queries: [] }),
  op(API.pluginRevoke, { overwrite: false, surfaces: [], queries: [] }),
  op(API.pluginRestart, { overwrite: false, surfaces: [], queries: [] }),
  op(API.pluginRetry, { overwrite: false, surfaces: [], queries: [] }),
  op(API.pluginOp, { overwrite: false, surfaces: [], queries: [] }),
  op(API.sessionDismissTurn, { overwrite: false, surfaces: [], queries: [] }),
]);

// Explicit read-direction allowlist: fields missing on older published Nodes
// that nsh settings code does not read. Guarded by test/nsh/unused_reads_test.go
// so the test fails immediately if nsh or any shared helper starts reading them.
export type UnusedReadEntry = {
  readonly operation: string;
  readonly dependency: string;
  readonly field: string;
  readonly property: string;
  readonly why: string;
};

export const UNUSED_READS: readonly UnusedReadEntry[] = [
  ...[
    API.agentAdd,
    API.agentInstall,
    API.agentUpdate,
    API.agentRefresh,
    API.agentSetOwn,
    API.providerSave,
    API.providerDelete,
    API.childDefaultsSave,
    API.projectSetChildDefaults,
  ].map((m) => ({
    operation: nameOf(m),
    dependency: AGENTS,
    field: ".vandra.app.v1.SessionCapabilities.archive_cascade",
    property: "archiveCascade",
    why: "None of these settings pages read Agent.sessionCapabilities.archiveCascade.",
  })),
  ...[API.nodeCheckUpdate, API.nodeSetUpdate, API.nodeInstallUpdate].flatMap((m) => [
    {
      operation: nameOf(m),
      dependency: UPDATE,
      field: ".vandra.app.v1.Update.last_failure",
      property: "lastFailure",
      why: "nsh UpdatesPage does not read Update.lastFailure.",
    },
    {
      operation: nameOf(m),
      dependency: UPDATE,
      field: ".vandra.app.v1.Update.available_sha256",
      property: "availableSha256",
      why: "nsh UpdatesPage does not read Update.availableSha256.",
    },
  ]),
];

function unusedFor(operation: string, dependency?: string): ReadonlySet<string> | undefined {
  const fields = UNUSED_READS.filter(
    (entry) =>
      entry.operation === operation &&
      (dependency === undefined || entry.dependency === dependency),
  ).map((entry) => entry.field);
  return fields.length > 0 ? new Set(fields) : undefined;
}

// Nodes predating release quarantine never mark a release as refused.
const optionalUpdateFields = new Set([".vandra.app.v1.Update.available_refused"]);

// Local agent account fields default cleanly on older Nodes that lack them;
// The payload check still refuses account writes to Nodes lacking the enum.
const OPTIONAL_SURFACE_READS: ReadonlyMap<string, ReadonlySet<string>> = new Map([
  [UPDATE, optionalUpdateFields],
  [
    AGENTS,
    new Set([".vandra.app.v1.Agent.agent_accounts", ".vandra.app.v1.Agent.agent_account_switch"]),
  ],
  [
    PROVIDERS,
    new Set([
      ".vandra.app.v1.Provider.agent",
      ".vandra.app.v1.Provider.account",
      ".vandra.app.v1.Provider.state",
      ".vandra.app.v1.Provider.restrictions",
      ".vandra.app.v1.Provider.account_models",
    ]),
  ],
]);

const OPTIONAL_SURFACE_ENUMS: ReadonlyMap<
  string,
  ReadonlyMap<string, ReadonlySet<string>>
> = new Map([
  [PROVIDERS, new Map([[".vandra.app.v1.ProviderKind", new Set(["PROVIDER_KIND_AGENT_ACCOUNT"])]])],
]);

// EngineProvider.kind inside bridge.engines / exit.hostEngines uses ProviderKind;
// older Nodes never return PROVIDER_KIND_AGENT_ACCOUNT, so reading them stays safe.
const OPTIONAL_QUERY_ENUMS: ReadonlyMap<string, ReadonlyMap<string, ReadonlySet<string>>> = new Map(
  [
    [
      nameOf(API.bridgeEngines),
      new Map([[".vandra.app.v1.ProviderKind", new Set(["PROVIDER_KIND_AGENT_ACCOUNT"])]]),
    ],
    [
      nameOf(API.exitHostEngines),
      new Map([[".vandra.app.v1.ProviderKind", new Set(["PROVIDER_KIND_AGENT_ACCOUNT"])]]),
    ],
  ],
);

function isOpenCommand(name: string, payload?: Uint8Array): boolean {
  if (OPEN.has(name)) return true;
  if (name !== REQUEST_ANSWER) return false;
  if (!payload || payload.byteLength === 0) return true;
  try {
    return !fromBinary(AnswerRequestSchema, payload).remember;
  } catch {
    // Undecodable request.answer payload cannot be confirmed remember=false.
    return false;
  }
}

const isOpenQuery = (name: string) => READ_QUERIES.has(name);
const isOpenChannel = (name: string) => OPEN.has(name);

function allowedOn(served: ServedInterface, name: string, payload?: Uint8Array): boolean {
  const dep = SETTING_OPS.get(name);
  if (!dep) return false;
  if (
    !served.takes(name, {
      overwrite: dep.overwrite,
      payload,
      unusedReads: unusedFor(name),
      optionalReads: dep.surfaces.includes(UPDATE) ? optionalUpdateFields : undefined,
    })
  )
    return false;
  for (const surface of dep.surfaces) {
    if (
      !served.shows(surface, {
        overwrite: dep.overwrite,
        unusedReads: unusedFor(name, surface),
        optionalReads: OPTIONAL_SURFACE_READS.get(surface),
        optionalReadEnums: OPTIONAL_SURFACE_ENUMS.get(surface),
      })
    )
      return false;
  }
  for (const q of dep.queries) {
    if (
      !served.takes(q, {
        overwrite: dep.overwrite,
        unusedReads: unusedFor(name, q),
        optionalReadEnums: OPTIONAL_QUERY_ENUMS.get(q),
      })
    )
      return false;
  }
  return true;
}

// A Failure's message starts with "keywire: state" and its code.
const unserved = (cause: unknown) =>
  cause instanceof Failure &&
  cause.code === "not_found" &&
  cause.message.startsWith("keywire: state not_found: no query named ");

// Pages show a message as it is, so this one is only what there is to say.
class Refused extends Failure {
  constructor(code: string, why: string) {
    super(code, why);
    this.message = why;
  }
}

const abortedSignal = () => {
  const ac = new AbortController();
  ac.abort();
  return ac.signal;
};

export type WriteGuardOptions = {
  retryMs?: number;
};

export class WriteGuard {
  writes: Writes = "checking";
  #listeners = new Set<(writes: Writes) => void>();
  #round = 0;
  #retry?: ReturnType<typeof setTimeout>;
  #asked?: Promise<ServedInterface | undefined>;
  #connected = false;
  #wanted = new Set<string>();
  #served?: ServedInterface;
  #probedLink?: unknown;
  #linkToken = {};
  #inFlight = new Set<AbortController>();
  readonly #remote: Remote;
  readonly #query: Remote["query"];
  readonly #retryMs: number;

  constructor(remote: Remote, opts?: WriteGuardOptions) {
    this.#remote = remote;
    this.#retryMs = opts?.retryMs ?? RETRY_MS;
    const query = remote.query.bind(remote);
    const command = remote.command.bind(remote);
    const openChannel = remote.openChannel.bind(remote);
    this.#query = query;
    // Set on the Remote itself, so that whoever holds it is guarded.
    remote.query = async (name, args, opts) => {
      if (!isOpenQuery(name)) {
        const why = await this.#admitForLink(name, args, opts?.signal);
        if (why) throw new Refused("interface", why);
      }
      try {
        return await query(name, args, opts);
      } catch (cause) {
        // The code stays: callers do without what a Node does not serve.
        throw unserved(cause) ? new Refused("not_found", MISMATCH) : cause;
      }
    };
    remote.command = markGuardedCommand(async (name, payload = new Uint8Array(), opts) => {
      if (isOpenCommand(name, payload)) {
        const outcome = await captureSyncCommandId(this.#remote, opts?.signal, () =>
          command(name, payload, opts),
        );
        return !outcome.accepted && outcome.code === "unknown_command"
          ? { ...outcome, message: MISMATCH }
          : outcome;
      }
      const why = await this.#admitForLink(name, payload, opts?.signal);
      if (why) return { accepted: false, code: "interface", message: why };
      // No await between #admitForLink returning "" and calling command().
      const { signal, cleanup, guardAborted } = this.#trackAbort(opts?.signal);
      try {
        const outcome = await captureSyncCommandId(this.#remote, signal, () =>
          command(name, payload, { ...opts, signal }),
        );
        return !outcome.accepted && outcome.code === "unknown_command"
          ? { ...outcome, message: MISMATCH }
          : outcome;
      } catch (cause) {
        // Only a command never sent rejects with the abort's own reason, or
        // with Stopped. One that was sent rejects as Uncertain: it may have run.
        if (guardAborted() && (cause === signal.reason || cause instanceof Stopped))
          return { accepted: false, code: "interface", message: UNCONFIRMED };
        throw cause;
      } finally {
        cleanup();
      }
    });
    remote.openChannel = async (name, payload, opts) => {
      if (isOpenChannel(name)) return openChannel(name, payload, opts);
      const why = await this.#admitForLink(name, payload, opts?.signal);
      if (why) throw new Refused("interface", why);
      // No await between #admitForLink returning "" and calling openChannel().
      const { signal, cleanup, guardAborted } = this.#trackAbort(opts?.signal);
      try {
        return await openChannel(name, payload, { ...opts, signal });
      } catch (cause) {
        if (guardAborted()) throw new Refused("interface", UNCONFIRMED);
        throw cause;
      } finally {
        cleanup();
      }
    };
    remote.watch((state) => {
      // Another link may lead to the Node restarted as another version.
      this.#invalidate();
      this.#connected = state === "connected";
      if (state !== "connected") this.#abortInFlight();
      this.#set("checking");
      if (this.#wanted.size > 0 && this.#connected) void this.#askCurrent();
    });
  }

  watch(listener: (writes: Writes) => void): () => void {
    this.#listeners.add(listener);
    listener(this.writes);
    return () => {
      this.#listeners.delete(listener);
    };
  }

  // status says whether every operation in ops is allowed on the current
  // probed Node. Empty ops returns the overall writes status.
  status(ops?: readonly string[]): Writes {
    if (!ops || ops.length === 0) return this.writes;
    if (this.writes === "checking") return "checking";
    if (!this.#served) return "refused";
    return ops.every((name) => allowedOn(this.#served!, name)) ? "allowed" : "refused";
  }

  // preflight confirms that operation name may be written on the current link
  // before a multi-step flow (such as accepting a share on a remote Node) runs.
  async preflight(name: string, payload?: Uint8Array, signal?: AbortSignal): Promise<void> {
    const why = await this.#admitForLink(name, payload, signal);
    if (why) throw new Refused("interface", why);
  }

  // want registers or clears a caller's interest in probing the Node's
  // catalogue (e.g. a settings page or the Bridge router picker). As long as
  // any source wants it, the Node is probed on connect and retried after
  // transient failures; once no source wants it, pending retries stop.
  want(source: string, wanted: boolean) {
    if (wanted) {
      this.#wanted.add(source);
      if (this.#connected) void this.#askCurrent();
      return;
    }
    this.#wanted.delete(source);
    if (this.#wanted.size === 0) {
      clearTimeout(this.#retry);
      this.#retry = undefined;
    }
  }

  #invalidate() {
    this.#round++;
    clearTimeout(this.#retry);
    this.#retry = undefined;
    this.#asked = undefined;
    this.#served = undefined;
    this.#probedLink = undefined;
    this.#linkToken = {};
  }

  #scheduleRetry(round: number) {
    if (this.#retry || this.#wanted.size === 0 || !this.#connected) return;
    this.#retry = setTimeout(() => {
      this.#retry = undefined;
      if (round === this.#round && this.#connected && this.#wanted.size > 0) {
        void this.#askCurrent();
      }
    }, this.#retryMs);
  }

  #abortInFlight() {
    const reason = new Refused("interface", UNCONFIRMED);
    for (const ac of [...this.#inFlight]) ac.abort(reason);
    this.#inFlight.clear();
  }

  #trackAbort(caller?: AbortSignal) {
    const ac = new AbortController();
    linkCommandSignal(caller, ac.signal);
    let byGuard = false;
    const onCaller = () => ac.abort(caller?.reason);
    if (caller) {
      if (caller.aborted) ac.abort(caller.reason);
      else caller.addEventListener("abort", onCaller, { once: true });
    }
    const origAbort = ac.abort.bind(ac);
    ac.abort = (reason?: unknown) => {
      if (reason instanceof Refused && reason.message === UNCONFIRMED && !caller?.aborted)
        byGuard = true;
      origAbort(reason);
    };
    this.#inFlight.add(ac);
    return {
      signal: ac.signal,
      guardAborted: () => byGuard,
      cleanup: () => {
        this.#inFlight.delete(ac);
        caller?.removeEventListener("abort", onCaller);
      },
    };
  }

  async #currentLink(): Promise<unknown | undefined> {
    if (typeof this.#remote.nextLink !== "function") {
      return this.#connected ? this.#linkToken : undefined;
    }
    const cur = await this.#remote.nextLink(abortedSignal());
    return cur?.link;
  }

  #linkStillCurrent(link: unknown): boolean {
    if (!this.#connected) return false;
    if (typeof this.#remote.linkIs === "function") return this.#remote.linkIs(link as never);
    return link === this.#linkToken;
  }

  async #askCurrent() {
    const round = this.#round;
    const link = await this.#currentLink();
    if (round !== this.#round || !this.#connected || this.#wanted.size === 0) return;
    if (!link) {
      this.#scheduleRetry(round);
      return;
    }
    if (this.#probedLink !== undefined && this.#probedLink !== link) {
      this.#invalidate();
      this.#set("checking");
    }
    this.#askFor(link);
  }

  #askFor(link: unknown) {
    if (!this.#connected) return;
    if (this.#asked && this.#probedLink === link) return;
    if (this.#probedLink !== undefined && this.#probedLink !== link) {
      this.#invalidate();
      this.#set("checking");
    }
    clearTimeout(this.#retry);
    this.#retry = undefined;
    this.#probedLink = link;
    this.#asked = this.#probe(this.#round, link);
  }

  // #admitForLink checks that the Remote is currently connected on a probed
  // link and that the Node allows name (with payload). Returns "" when
  // allowed, or the user-facing refusal reason. Callers invoke command() or
  // openChannel() synchronously after this resolves with "".
  async #admitForLink(name: string, payload?: Uint8Array, signal?: AbortSignal): Promise<string> {
    const throwIfAborted = () => {
      if (signal?.aborted) {
        throw signal.reason instanceof Error
          ? signal.reason
          : new Error("The request was cancelled.");
      }
    };
    const awaitWithSignal = <T>(work: Promise<T>): Promise<T> => {
      if (!signal) return work;
      throwIfAborted();
      return new Promise<T>((resolve, reject) => {
        const onAbort = () =>
          reject(
            signal.reason instanceof Error
              ? signal.reason
              : new Error("The request was cancelled."),
          );
        signal.addEventListener("abort", onAbort, { once: true });
        work.then(
          (value) => {
            signal.removeEventListener("abort", onAbort);
            resolve(value);
          },
          (cause) => {
            signal.removeEventListener("abort", onAbort);
            reject(cause);
          },
        );
      });
    };
    for (let attempt = 0; attempt < MAX_LINK_RETRIES; attempt++) {
      throwIfAborted();
      const link = await awaitWithSignal(this.#currentLink());
      if (!link) return UNCONFIRMED;
      if (
        this.#probedLink !== link ||
        (!this.#served && !this.#asked && this.writes === "checking")
      )
        this.#askFor(link);
      const pending = this.#asked;
      const served = pending ? await awaitWithSignal(pending) : this.#served;
      // Synchronous verification after all awaits: if link changed or dropped,
      // loop to re-probe on the replacement link (or refuse if disconnected).
      if (!this.#linkStillCurrent(link)) continue;
      if (!served) {
        if (this.writes === "refused") return MISMATCH;
        return UNCONFIRMED;
      }
      if (this.#probedLink !== link) continue;
      return allowedOn(served, name, payload) ? "" : MISMATCH;
    }
    return UNCONFIRMED;
  }

  #set(writes: Writes, force = false) {
    if (this.writes === writes && !force) return;
    this.writes = writes;
    for (const listener of [...this.#listeners]) listener(writes);
  }

  async #probe(round: number, link: unknown): Promise<ServedInterface | undefined> {
    const stop = new AbortController();
    const timer = setTimeout(() => stop.abort(new Error("The Node did not answer.")), PROBE_MS);
    let served: ServedInterface | undefined;
    let again = false;
    try {
      served = new ServedInterface(
        await this.#query(PROBE, new Uint8Array(), { signal: stop.signal }),
      );
    } catch (cause) {
      again = !unserved(cause);
    } finally {
      clearTimeout(timer);
    }
    if (round !== this.#round || !this.#linkStillCurrent(link)) {
      if (round === this.#round) {
        this.#invalidate();
        this.#set("checking");
        if (this.#wanted.size > 0 && this.#connected) void this.#askCurrent();
      }
      return undefined;
    }
    if (again) {
      // Transient failure (busy/timeout): version is unconfirmed, not a mismatch.
      // Clear probe state so the next write or retry timer asks again.
      this.#served = undefined;
      this.#asked = undefined;
      this.#probedLink = undefined;
      this.#set("checking");
      this.#scheduleRetry(round);
      return undefined;
    }
    this.#served = served;
    this.#probedLink = link;
    const allAllowed = !!served && [...SETTING_OPS.keys()].every((name) => allowedOn(served, name));
    this.#set(allAllowed ? "allowed" : "refused", true);
    return served;
  }
}

const guards = new WeakMap<Remote, WriteGuard>();

// guardWrites guards remote, once however often it is asked.
export function guardWrites(remote: Remote, opts?: WriteGuardOptions): WriteGuard {
  let guard = guards.get(remote);
  if (!guard) {
    guard = new WriteGuard(remote, opts);
    guards.set(remote, guard);
  }
  return guard;
}

// guardFor returns the WriteGuard attached to remote, if any.
export function guardFor(remote: object): WriteGuard | undefined {
  return guards.get(remote as Remote);
}
