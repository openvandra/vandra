import { fromBinary } from "@bufbuild/protobuf";
import { Failure, type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  type ConfiguredPlugin,
  ConfiguredPluginSchema,
  configurePlugin,
  type Disabled,
  disablePlugin,
  enablePlugin,
  listPlugins,
  type PluginConfig,
  type PluginDetail,
  type PluginInstance,
  type PluginStats,
  type RevokedPlugin,
  readPlugin,
  readPluginOp,
  readPluginStats,
  restartPlugin,
  retryPlugin,
  revokePlugin,
} from "@vandra/app";
import { permissionState } from "../views/pluginGuards.ts";
import {
  decodeConfigScalar,
  indexConfigFields,
  type PluginConfigDraft,
  type PluginConfigScalar,
  parsePluginSchema,
} from "../views/pluginSchema.ts";
import { sanitizePluginText } from "../views/pluginText.ts";
import { PluginDrafts, sameVersion } from "./plugin-drafts.ts";
import {
  COMMAND_TIMEOUT_MS,
  commandWithin,
  READ_TIMEOUT_MS,
  readWithin,
  withSignal,
} from "./timeout.ts";
import { MISMATCH, type Writes } from "./write-guard.ts";

export type PluginScopeTarget =
  | { readonly scope: "node"; readonly sessionId?: undefined }
  | { readonly scope: "session"; readonly sessionId: string };

export type PluginLoadStatus =
  | "idle"
  | "loading"
  | "ready"
  | "needs-update"
  | "forbidden"
  | "offline"
  | "not-found"
  | "error";

export type PluginListEntry = {
  readonly status: PluginLoadStatus;
  readonly plugins: readonly PluginInstance[];
  readonly updatedAt?: number;
  readonly error?: string;
  readonly refreshing: boolean;
};

export type PluginDetailEntry = {
  readonly status: PluginLoadStatus;
  readonly detail?: PluginDetail;
  readonly stats?: PluginStats;
  readonly statsLoading?: boolean;
  readonly statsError?: string;
  readonly updatedAt?: number;
  readonly error?: string;
  readonly refreshing: boolean;
};

export type PluginActionKind = "configure" | "enable" | "disable" | "revoke" | "restart" | "retry";

export type PluginOpPhase =
  | "pending"
  | "uncertain"
  | "checking"
  | "verifying"
  | "read-failed"
  | "changed"
  | "accepted"
  | "conflict"
  | "rejected";

export type PluginOpRecord = {
  readonly key: string;
  readonly networkId: string;
  readonly nodeId: string;
  readonly instance: string;
  readonly scope: "node" | "session";
  readonly sessionId: string;
  readonly action: PluginActionKind;
  readonly phase: PluginOpPhase;
  readonly commandId?: Uint8Array;
  readonly error?: string;
  readonly notFound?: boolean;
  readonly hidden?: boolean;
  readonly permission?: string;
  readonly reviewedState?: boolean;
  readonly originKey?: string;
  readonly notWritten?: string;
  readonly conflict?: ConfiguredPlugin;
  readonly checkStatus?: "pending" | "missing" | "failed";
  readonly updatedAt: number;
};

type Mutable<T> = { -readonly [K in keyof T]: T[K] };

type Submission = {
  fields: PluginConfigDraft;
  generation: string;
  schemaRevision: string;
  expectedRevision: string;
  parentRevision: string;
  set: Readonly<Record<string, PluginConfigScalar>>;
  unset: readonly string[];
};

function matchesSubmission(submitted: Submission, config: PluginConfig) {
  const fields = indexConfigFields(config);
  const entries = Object.entries(submitted.set);
  // An inherited value equal to the requested override is still not a local override.
  return (
    entries.length + submitted.unset.length > 0 &&
    entries.every(([name, value]) => decodeConfigScalar(fields.get(name)?.localJson) === value) &&
    submitted.unset.every((name) => {
      const field = fields.get(name);
      return field?.localJson.length === 0 && field.secretSet === undefined;
    })
  );
}

type InternalOp = Mutable<PluginOpRecord> & {
  controller?: AbortController;
  submitted?: Submission;
  receipt?: ConfiguredPlugin;
};

const MAX_CACHE_ENTRIES = 64;
const MAX_OP_RECORDS = 128;

export function scopeKeyOf(target: PluginScopeTarget): string {
  return target.scope === "session" ? `session:${target.sessionId}` : "node";
}

export function listCacheKey(
  networkId: string,
  nodeId: string,
  target: PluginScopeTarget = { scope: "node" },
): string {
  return `${networkId}\0${nodeId}\0${scopeKeyOf(target)}`;
}

export function detailCacheKey(
  networkId: string,
  nodeId: string,
  instance: string,
  target: PluginScopeTarget = { scope: "node" },
): string {
  return `${networkId}\0${nodeId}\0${instance}\0${scopeKeyOf(target)}`;
}

export function pluginOpKey(
  networkId: string,
  nodeId: string,
  instance: string,
  action: PluginActionKind,
  target: PluginScopeTarget = { scope: "node" },
): string {
  const config = action === "configure";
  return `${detailCacheKey(networkId, nodeId, instance, config ? target : undefined)}\0${config ? action : "runtime"}`;
}

export function isLegacyPluginError(cause: unknown): boolean {
  if (cause instanceof Failure) {
    if (cause.code === "unknown_command") return true;
    if (cause.code === "interface" && cause.message.endsWith(MISMATCH)) return true;
  }
  const msg = cause instanceof Error ? cause.message : String(cause);
  return (
    /^(?:keywire: state not_found: )?no (query|command) named plugin\./.test(msg) ||
    msg === MISMATCH
  );
}

export function isForbiddenPluginError(cause: unknown): boolean {
  return cause instanceof Failure && cause.code === "forbidden";
}

export function pluginConfigureWritesStatus(
  writes: Writes | undefined,
): "ready" | "checking" | "needs-update" {
  if (writes === "allowed") return "ready";
  if (writes === "refused") return "needs-update";
  return "checking";
}

export function operationLocked(op?: PluginOpRecord) {
  return !!op && !["accepted", "rejected", "conflict"].includes(op.phase);
}

export function canReviewOperation(op?: PluginOpRecord) {
  return op?.phase === "changed" || (op?.phase === "uncertain" && !!op.reviewedState && !op.hidden);
}

function opScope(op: PluginOpRecord): PluginScopeTarget {
  return op.scope === "session" ? { scope: "session", sessionId: op.sessionId } : { scope: "node" };
}

function errorText(cause: unknown) {
  return sanitizePluginText(cause instanceof Error ? cause.message : String(cause));
}

function reached(op: PluginOpRecord, detail: PluginDetail) {
  const plugin = detail.plugin;
  if (!plugin || plugin.id !== op.instance) return false;
  switch (op.action) {
    case "enable":
      return plugin.enabled && !plugin.disabledHere;
    case "disable":
      return !plugin.enabled || plugin.disabledHere;
    case "revoke":
      return permissionState(detail.grants, op.permission ?? "") !== "granted";
    default:
      return false;
  }
}

function lruSet<V>(map: Map<string, V>, key: string, value: V, max: number) {
  map.delete(key);
  map.set(key, value);
  while (map.size > max) {
    const oldest = map.keys().next().value;
    if (oldest === undefined) break;
    map.delete(oldest);
  }
}

export type PluginRemote = Pick<Remote, "query" | "command" | "pendingCommands" | "outcome">;

export class PluginMemory {
  readonly drafts = new PluginDrafts();
  readonly ops = new Map<string, InternalOp>();
  identity?: string;
}

/**
 * Bounded, target-scoped cache and operation tracker for Node plugins.
 * Never caches secret values, never optimistically flips security-sensitive
 * state, and binds every read and write to its originating (network, node).
 */
export class PluginsClient {
  #lists = new Map<string, PluginListEntry>();
  #details = new Map<string, PluginDetailEntry>();
  #listeners = new Set<() => void>();
  #memory: PluginMemory;

  constructor(memory = new PluginMemory()) {
    this.#memory = memory;
  }

  get drafts() {
    return this.#memory.drafts;
  }

  get #ops() {
    return this.#memory.ops;
  }

  bindIdentity(networkId: string, ownKey: string) {
    const identity = `${networkId}\0${ownKey}`;
    if (this.#memory.identity && this.#memory.identity !== identity) this.clearAll();
    this.#memory.identity = identity;
  }

  detach() {
    const memory = this.#memory;
    // A late reply from this connection must not settle an operation on the next client.
    this.#memory = new PluginMemory();
    this.#lists.clear();
    this.#details.clear();
    for (const [key, op] of memory.ops) {
      if (op.phase === "pending" || op.phase === "checking") {
        op.phase = "uncertain";
        op.controller?.abort();
      } else if (op.phase === "verifying") {
        op.phase = "read-failed";
      } else if (!operationLocked(op) && op.phase !== "conflict") {
        memory.ops.delete(key);
      }
    }
  }

  watch(listener: () => void): () => void {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  }

  #notify() {
    for (const listener of [...this.#listeners]) listener();
  }

  clearNetwork(networkId: string) {
    this.drafts.clear(networkId);
    let changed = false;
    for (const key of [...this.#lists.keys()]) {
      if (key.startsWith(`${networkId}\0`)) {
        this.#lists.delete(key);
        changed = true;
      }
    }
    for (const key of [...this.#details.keys()]) {
      if (key.startsWith(`${networkId}\0`)) {
        this.#details.delete(key);
        changed = true;
      }
    }
    for (const [key, op] of [...this.#ops.entries()]) {
      if (op.networkId === networkId) {
        op.controller?.abort();
        this.#ops.delete(key);
        changed = true;
      }
    }
    if (changed) this.#notify();
  }

  clearAll() {
    for (const op of this.#ops.values()) op.controller?.abort();
    this.#memory.identity = undefined;
    this.drafts.clear();
    this.#lists.clear();
    this.#details.clear();
    this.#ops.clear();
    this.#notify();
  }

  getList(
    networkId: string,
    nodeId: string,
    target: PluginScopeTarget = { scope: "node" },
  ): PluginListEntry {
    return (
      this.#lists.get(listCacheKey(networkId, nodeId, target)) ?? {
        status: "idle",
        plugins: [],
        refreshing: false,
      }
    );
  }

  getDetail(
    networkId: string,
    nodeId: string,
    instance: string,
    target: PluginScopeTarget = { scope: "node" },
  ): PluginDetailEntry {
    return (
      this.#details.get(detailCacheKey(networkId, nodeId, instance, target)) ?? {
        status: "idle",
        refreshing: false,
      }
    );
  }

  getOp(
    networkId: string,
    nodeId: string,
    instance: string,
    action: PluginActionKind,
    target: PluginScopeTarget = { scope: "node" },
  ): PluginOpRecord | undefined {
    const op = this.#ops.get(pluginOpKey(networkId, nodeId, instance, action, target));
    if (!op) return undefined;
    const { controller: _c, submitted: _s, receipt: _r, ...pub } = op;
    return pub;
  }

  opsForNode(networkId: string, nodeId: string): readonly PluginOpRecord[] {
    const out: PluginOpRecord[] = [];
    for (const op of this.#ops.values()) {
      if (op.networkId === networkId && op.nodeId === nodeId) {
        const { controller: _c, submitted: _s, receipt: _r, ...pub } = op;
        out.push(pub);
      }
    }
    return out;
  }

  seedList(
    networkId: string,
    nodeId: string,
    plugins: readonly PluginInstance[],
    target: PluginScopeTarget = { scope: "node" },
    status: PluginLoadStatus = "ready",
    updatedAt = Date.now(),
  ) {
    lruSet(
      this.#lists,
      listCacheKey(networkId, nodeId, target),
      { status, plugins, updatedAt, refreshing: false },
      MAX_CACHE_ENTRIES,
    );
    this.#notify();
  }

  seedDetail(
    networkId: string,
    nodeId: string,
    instance: string,
    detail: PluginDetail,
    target: PluginScopeTarget = { scope: "node" },
    stats?: PluginStats,
    updatedAt = Date.now(),
  ) {
    lruSet(
      this.#details,
      detailCacheKey(networkId, nodeId, instance, target),
      { status: "ready", detail, stats, updatedAt, refreshing: false },
      MAX_CACHE_ENTRIES,
    );
    this.#notify();
  }

  async refreshList(
    networkId: string,
    nodeId: string,
    remote: PluginRemote | undefined,
    target: PluginScopeTarget = { scope: "node" },
    opts: { timeoutMs?: number; signal?: AbortSignal } = {},
  ): Promise<PluginListEntry> {
    const key = listCacheKey(networkId, nodeId, target);
    const prev = this.#lists.get(key);
    if (!remote) {
      const offline: PluginListEntry = {
        status: "offline",
        plugins: prev?.plugins ?? [],
        updatedAt: prev?.updatedAt,
        refreshing: false,
      };
      lruSet(this.#lists, key, offline, MAX_CACHE_ENTRIES);
      this.#notify();
      return offline;
    }
    const loading: PluginListEntry = {
      status: prev?.plugins.length ? prev.status : "loading",
      plugins: prev?.plugins ?? [],
      updatedAt: prev?.updatedAt,
      refreshing: true,
    };
    lruSet(this.#lists, key, loading, MAX_CACHE_ENTRIES);
    this.#notify();
    try {
      const res = await readWithin(
        (sig) =>
          listPlugins(
            remote,
            target.scope === "session" ? { scope: "session", sessionId: target.sessionId } : {},
            sig,
          ),
        { ms: opts.timeoutMs ?? READ_TIMEOUT_MS, signal: opts.signal },
      );
      if (this.#lists.get(key) !== loading) return this.getList(networkId, nodeId, target);
      const next: PluginListEntry = {
        status: "ready",
        plugins: res.plugins,
        updatedAt: Date.now(),
        refreshing: false,
      };
      lruSet(this.#lists, key, next, MAX_CACHE_ENTRIES);
      this.#notify();
      return next;
    } catch (cause) {
      if (this.#lists.get(key) !== loading) return this.getList(networkId, nodeId, target);
      let status: PluginLoadStatus = "error";
      let plugins = prev?.plugins ?? [];
      if (isLegacyPluginError(cause)) {
        status = "needs-update";
        plugins = [];
      } else if (cause instanceof Failure && cause.code === "not_found") {
        status = "not-found";
        plugins = [];
      } else if (isForbiddenPluginError(cause)) {
        status = "forbidden";
        plugins = [];
        this.#dropNodeCache(networkId, nodeId);
      }
      const next: PluginListEntry = {
        status,
        plugins,
        updatedAt: status === "forbidden" ? undefined : prev?.updatedAt,
        error: errorText(cause),
        refreshing: false,
      };
      lruSet(this.#lists, key, next, MAX_CACHE_ENTRIES);
      this.#notify();
      return next;
    }
  }

  async refreshDetail(
    networkId: string,
    nodeId: string,
    instance: string,
    remote: PluginRemote | undefined,
    target: PluginScopeTarget = { scope: "node" },
    opts: { includeStats?: boolean; timeoutMs?: number; signal?: AbortSignal } = {},
  ): Promise<PluginDetailEntry> {
    const key = detailCacheKey(networkId, nodeId, instance, target);
    const prev = this.#details.get(key);
    // Only a read started after a receipt may release that operation.
    const verifying = this.#verificationOps(networkId, nodeId, instance, target);
    if (!remote) {
      const offline: PluginDetailEntry = {
        status: "offline",
        detail: prev?.detail,
        stats: prev?.stats,
        updatedAt: prev?.updatedAt,
        refreshing: false,
      };
      lruSet(this.#details, key, offline, MAX_CACHE_ENTRIES);
      this.#verify(verifying, undefined);
      this.#notify();
      return offline;
    }
    const loading: PluginDetailEntry = {
      status: prev?.detail ? prev.status : "loading",
      detail: prev?.detail,
      stats: prev?.stats,
      updatedAt: prev?.updatedAt,
      refreshing: true,
    };
    lruSet(this.#details, key, loading, MAX_CACHE_ENTRIES);
    this.#notify();
    try {
      const detail = await readWithin(
        (sig) =>
          readPlugin(
            remote,
            target.scope === "session"
              ? { instance, scope: "session", sessionId: target.sessionId }
              : { instance },
            sig,
          ),
        { ms: opts.timeoutMs ?? READ_TIMEOUT_MS, signal: opts.signal },
      );
      if (this.#details.get(key) !== loading) {
        return this.getDetail(networkId, nodeId, instance, target);
      }
      if (
        detail.plugin?.id !== instance ||
        (detail.config && detail.config.sessionId !== (target.sessionId ?? ""))
      ) {
        throw new Error("The machine returned details for a different plugin or session.");
      }
      const next: PluginDetailEntry = {
        status: "ready",
        detail,
        stats:
          prev?.detail?.plugin?.generation === detail.plugin?.generation ? prev?.stats : undefined,
        statsLoading: opts.includeStats && target.scope === "node",
        updatedAt: Date.now(),
        refreshing: false,
      };
      lruSet(this.#details, key, next, MAX_CACHE_ENTRIES);
      this.#verify(verifying, detail);
      this.#notify();
      if (next.statsLoading) {
        void readWithin((sig) => readPluginStats(remote, instance, sig), {
          ms: opts.timeoutMs ?? READ_TIMEOUT_MS,
          signal: opts.signal,
        }).then(
          (stats) => {
            if (this.#details.get(key) !== next) return;
            this.#details.set(key, { ...next, stats, statsLoading: false });
            this.#notify();
          },
          (cause) => {
            if (this.#details.get(key) !== next) return;
            this.#details.set(key, { ...next, statsLoading: false, statsError: errorText(cause) });
            this.#notify();
          },
        );
      }
      return next;
    } catch (cause) {
      if (this.#details.get(key) !== loading) {
        return this.getDetail(networkId, nodeId, instance, target);
      }
      let status: PluginLoadStatus = "error";
      let detail = prev?.detail;
      if (isLegacyPluginError(cause)) {
        status = "needs-update";
        detail = undefined;
      } else if (cause instanceof Failure && cause.code === "not_found") {
        status = "not-found";
        detail = undefined;
      } else if (isForbiddenPluginError(cause)) {
        status = "forbidden";
        detail = undefined;
      }
      const next: PluginDetailEntry = {
        status,
        detail,
        stats: status === "forbidden" ? undefined : prev?.stats,
        updatedAt: status === "forbidden" ? undefined : prev?.updatedAt,
        error: errorText(cause),
        refreshing: false,
      };
      lruSet(this.#details, key, next, MAX_CACHE_ENTRIES);
      this.#verify(verifying, undefined);
      this.#notify();
      return next;
    }
  }

  #dropNodeCache(networkId: string, nodeId: string) {
    const prefix = `${networkId}\0${nodeId}\0`;
    for (const key of [...this.#details.keys()]) {
      if (key.startsWith(prefix)) this.#details.delete(key);
    }
  }

  stopWaiting(
    networkId: string,
    nodeId: string,
    instance: string,
    action: PluginActionKind,
    target: PluginScopeTarget = { scope: "node" },
  ) {
    const op = this.#ops.get(pluginOpKey(networkId, nodeId, instance, action, target));
    op?.controller?.abort();
  }

  dismissOp(
    networkId: string,
    nodeId: string,
    instance: string,
    action: PluginActionKind,
    target: PluginScopeTarget = { scope: "node" },
  ) {
    const key = pluginOpKey(networkId, nodeId, instance, action, target);
    const op = this.#ops.get(key);
    if (!op || op.action !== action) return false;
    if (op.phase === "uncertain") op.hidden = true;
    else if (operationLocked(op)) return false;
    else this.#ops.delete(key);
    this.#notify();
    return true;
  }

  acknowledgeReview(key: string) {
    const op = this.#ops.get(key);
    if (!canReviewOperation(op)) return;
    this.#ops.delete(key);
    this.#notify();
  }

  #verificationOps(network: string, node: string, instance: string, target: PluginScopeTarget) {
    const keys = [pluginOpKey(network, node, instance, "configure", target)];
    if (target.scope === "node") keys.push(pluginOpKey(network, node, instance, "enable"));
    const result: InternalOp[] = [];
    for (const key of keys) {
      const op = this.#ops.get(key);
      if (op && (op.phase === "verifying" || op.phase === "read-failed")) {
        op.phase = "verifying";
        result.push(op);
      }
    }
    return result;
  }

  #verify(ops: InternalOp[], detail: PluginDetail | undefined) {
    for (const op of ops) {
      if (this.#ops.get(op.key) !== op) continue;
      const plugin = detail?.plugin;
      if (!detail || !plugin || plugin.id !== op.instance) {
        op.phase = "read-failed";
        continue;
      }
      if (op.action !== "configure") {
        op.phase =
          op.action === "restart" || op.action === "retry" || reached(op, detail)
            ? "accepted"
            : "changed";
        continue;
      }
      const config = detail.config;
      const receipt = op.receipt;
      if (
        !config ||
        config.sessionId !== op.sessionId ||
        !receipt ||
        receipt.instance !== op.instance ||
        receipt.sessionId !== op.sessionId
      ) {
        op.phase = "read-failed";
        continue;
      }
      if (receipt.conflict) {
        op.phase = "conflict";
        op.conflict = { ...receipt, current: config };
      } else if (
        config.revision !== receipt.revision ||
        config.parentRevision !== receipt.parentRevision ||
        (receipt.generation && plugin.generation !== receipt.generation)
      ) {
        op.phase = "changed";
      } else {
        this.#acceptConfig(op, config, plugin.generation);
      }
      op.receipt = undefined;
      op.submitted = undefined;
    }
  }

  #acceptConfig(op: InternalOp, config: PluginConfig, generation: string) {
    const key = detailCacheKey(op.networkId, op.nodeId, op.instance, opScope(op));
    op.phase = "accepted";
    if (op.submitted) this.drafts.acknowledge(key, op.submitted.fields, config, generation);
    op.submitted = undefined;
  }

  #complete(op: InternalOp, remote: PluginRemote, receipt?: ConfiguredPlugin) {
    if (this.#ops.get(op.key) !== op) return;
    op.hidden = false;
    op.error = undefined;
    op.checkStatus = undefined;
    op.updatedAt = Date.now();
    op.phase = "verifying";
    op.receipt = receipt;
    const target = opScope(op);
    const { networkId, nodeId, instance } = op;
    if (
      receipt?.conflict &&
      receipt.current &&
      receipt.current.sessionId === op.sessionId &&
      receipt.instance === instance &&
      receipt.sessionId === op.sessionId
    ) {
      const key = detailCacheKey(networkId, nodeId, instance, target);
      const prev = this.#details.get(key);
      if (
        prev?.detail &&
        !prev.refreshing &&
        prev.detail.plugin?.generation === receipt.generation
      ) {
        const detail = { ...prev.detail, config: receipt.current };
        this.#details.set(key, {
          ...prev,
          detail,
          statsLoading: false,
          refreshing: false,
          updatedAt: Date.now(),
        });
        this.#verify([op], detail);
        this.#notify();
        return;
      }
    }
    if (op.action === "enable" || op.action === "disable") {
      void this.refreshList(networkId, nodeId, remote);
    }
    return this.refreshDetail(networkId, nodeId, instance, remote, target, {
      includeStats: op.action === "restart" || op.action === "retry",
    });
  }

  #reject(op: InternalOp, cause: unknown) {
    op.phase = "rejected";
    op.hidden = false;
    op.notFound =
      cause === "not_found" ||
      (cause instanceof Failure && cause.code === "not_found" && !isLegacyPluginError(cause));
    op.error = errorText(cause);
    op.checkStatus = undefined;
    op.submitted = undefined;
    op.updatedAt = Date.now();
    this.#notify();
  }

  async #runMutation<T>(
    networkId: string,
    nodeId: string,
    instance: string,
    action: PluginActionKind,
    target: PluginScopeTarget,
    remote: PluginRemote,
    send: (signal: AbortSignal) => Promise<T>,
    opts: {
      timeoutMs?: number;
      permission?: string;
      originKey?: string;
      submitted?: Submission;
      receipt?: (value: T) => ConfiguredPlugin;
      notice?: (value: T) => string;
    } = {},
  ): Promise<T> {
    const key = pluginOpKey(networkId, nodeId, instance, action, target);
    const existing = this.#ops.get(key);
    if (operationLocked(existing) || existing?.phase === "conflict") {
      if (existing?.hidden) void this.checkOutcome(key, remote);
      throw new Error("Previous operation has not finished. Check its outcome first.");
    }
    this.#ops.delete(key);
    if (this.#ops.size >= MAX_OP_RECORDS) {
      const oldest = [...this.#ops.values()].find(
        (op) => !operationLocked(op) && op.phase !== "conflict",
      );
      if (!oldest) throw new Error("Check outstanding operations before starting another.");
      this.#ops.delete(oldest.key);
    }
    const controller = new AbortController();
    const op: InternalOp = {
      key,
      networkId,
      nodeId,
      instance,
      scope: target.scope,
      sessionId: target.sessionId ?? "",
      action,
      phase: "pending",
      updatedAt: Date.now(),
      controller,
      permission: opts.permission,
      originKey: opts.originKey,
      submitted: opts.submitted,
    };
    this.#ops.set(key, op);
    this.#notify();
    const current = () =>
      this.#ops.get(key) === op &&
      (op.phase === "pending" || op.phase === "uncertain" || op.phase === "checking");
    const accepted = (value: T) => {
      if (!current()) return;
      op.notWritten = sanitizePluginText(opts.notice?.(value));
      void this.#complete(op, remote, opts.receipt?.(value));
    };
    try {
      const value = await commandWithin(send, {
        ms: opts.timeoutMs ?? COMMAND_TIMEOUT_MS,
        signal: controller.signal,
        remote,
        onLate: accepted,
        onLateError: (cause) => {
          if (!current()) return;
          if (cause instanceof Failure) this.#reject(op, cause);
          else if (cause instanceof Uncertain && !op.commandId?.length) {
            op.commandId = cause.id.slice();
            this.#notify();
          }
        },
      });
      accepted(value);
      return value;
    } catch (cause) {
      // Cancellation delivers the captured wire ID after detach has moved the lock.
      if (cause instanceof Uncertain && (cause.id.length || !op.commandId)) {
        op.commandId = cause.id.slice();
      }
      if (current() && op.phase === "pending") {
        if (cause instanceof Uncertain) {
          op.phase = "uncertain";
          op.updatedAt = Date.now();
          if (!controller.signal.aborted) void this.checkOutcome(key, remote);
        } else this.#reject(op, cause);
      }
      throw cause;
    } finally {
      op.controller = undefined;
      this.#notify();
    }
  }

  async configure(
    networkId: string,
    nodeId: string,
    remote: PluginRemote,
    req: {
      instance: string;
      generation: string;
      target: PluginScopeTarget;
      schemaRevision: string;
      expectedRevision: string;
      parentRevision?: string;
      set: Readonly<Record<string, boolean | number | string>>;
      unset: readonly string[];
    },
    opts: { timeoutMs?: number } = {},
  ): Promise<ConfiguredPlugin> {
    const key = detailCacheKey(networkId, nodeId, req.instance, req.target);
    const edit = this.drafts.get(key);
    const current = this.#details.get(key)?.detail;
    if (
      edit &&
      current?.config &&
      !sameVersion(edit, current.config, current.plugin?.generation ?? "")
    ) {
      throw new Error("Review the changed settings before saving.");
    }
    const schema = parsePluginSchema((edit?.base ?? current?.config)?.schemaJson);
    if (
      schema.ok &&
      [...Object.keys(req.set), ...req.unset].some((name) => schema.schema.byName.get(name)?.secret)
    ) {
      throw new Error("Secret settings cannot be changed here.");
    }
    const version = {
      generation: edit?.generation ?? req.generation,
      schemaRevision: edit?.base.schemaRevision ?? req.schemaRevision,
      expectedRevision: edit?.base.revision ?? req.expectedRevision,
      parentRevision:
        req.target.scope === "session"
          ? (edit?.base.parentRevision ?? req.parentRevision ?? "")
          : "",
    };
    const submitted: Submission = {
      ...version,
      fields: Object.fromEntries(
        Object.entries(edit?.fields ?? {}).filter(
          ([name]) => Object.hasOwn(req.set, name) || req.unset.includes(name),
        ),
      ),
      set: { ...req.set },
      unset: [...req.unset],
    };
    return this.#runMutation(
      networkId,
      nodeId,
      req.instance,
      "configure",
      req.target,
      remote,
      (sig) =>
        configurePlugin(withSignal(remote, sig), {
          instance: req.instance,
          ...version,
          scope: req.target.scope,
          sessionId: req.target.sessionId ?? "",
          set: Object.keys(submitted.set).length
            ? new TextEncoder().encode(JSON.stringify(submitted.set))
            : new Uint8Array(),
          unset: [...submitted.unset],
        }),
      { timeoutMs: opts.timeoutMs, submitted, receipt: (value) => value },
    );
  }

  async enable(
    networkId: string,
    nodeId: string,
    remote: PluginRemote,
    instance: string,
    opts: { timeoutMs?: number; originKey?: string } = {},
  ): Promise<void> {
    await this.#runMutation(
      networkId,
      nodeId,
      instance,
      "enable",
      { scope: "node" },
      remote,
      (sig) => enablePlugin(withSignal(remote, sig), instance),
      opts,
    );
  }

  async disable(
    networkId: string,
    nodeId: string,
    remote: PluginRemote,
    instance: string,
    confirm = "",
    opts: { timeoutMs?: number; originKey?: string } = {},
  ): Promise<Disabled> {
    return this.#runMutation(
      networkId,
      nodeId,
      instance,
      "disable",
      { scope: "node" },
      remote,
      (sig) => disablePlugin(withSignal(remote, sig), instance, confirm),
      { ...opts, notice: (out) => out.notWritten },
    );
  }

  async revoke(
    networkId: string,
    nodeId: string,
    remote: PluginRemote,
    req: Parameters<typeof revokePlugin>[1],
    opts: { timeoutMs?: number; originKey?: string } = {},
  ): Promise<RevokedPlugin> {
    return this.#runMutation(
      networkId,
      nodeId,
      req.instance ?? "",
      "revoke",
      { scope: "node" },
      remote,
      (sig) => revokePlugin(withSignal(remote, sig), req),
      { ...opts, permission: req.permission },
    );
  }

  async restart(
    networkId: string,
    nodeId: string,
    remote: PluginRemote,
    instance: string,
    opts: { timeoutMs?: number; originKey?: string } = {},
  ): Promise<void> {
    await this.#runMutation(
      networkId,
      nodeId,
      instance,
      "restart",
      { scope: "node" },
      remote,
      (sig) => restartPlugin(withSignal(remote, sig), instance),
      opts,
    );
  }

  async retry(
    networkId: string,
    nodeId: string,
    remote: PluginRemote,
    instance: string,
    opts: { timeoutMs?: number; originKey?: string } = {},
  ): Promise<void> {
    await this.#runMutation(
      networkId,
      nodeId,
      instance,
      "retry",
      { scope: "node" },
      remote,
      (sig) => retryPlugin(withSignal(remote, sig), instance),
      opts,
    );
  }

  async checkOutcome(
    key: string,
    remote: PluginRemote | undefined,
    opts: { timeoutMs?: number } = {},
  ) {
    const op = this.#ops.get(key);
    if (!op) return undefined;
    if (op.phase === "uncertain")
      await this.#lookup(key, remote, opts.timeoutMs ?? READ_TIMEOUT_MS);
    if (this.#ops.get(key) !== op) return undefined;
    return this.getOp(op.networkId, op.nodeId, op.instance, op.action, opScope(op));
  }

  async #lookup(key: string, remote: PluginRemote | undefined, ms: number) {
    const op = this.#ops.get(key);
    if (!op || op.phase !== "uncertain") return;
    const id = op.commandId;
    op.hidden = false;
    op.reviewedState = false;
    if (!remote) {
      op.checkStatus = "failed";
      this.#notify();
      return;
    }
    op.phase = "checking";
    op.checkStatus = undefined;
    this.#notify();
    const checking = () => this.#ops.get(key) === op && op.phase === "checking";
    try {
      if (id?.length === 16) {
        const result = await this.#readOutcome(op, remote, id, ms);
        if (!checking()) return;
        if (result?.status === "pending") {
          op.checkStatus = "pending";
          return;
        }
        if (result?.status === "rejected" || result?.status === "failed") {
          this.#reject(op, result.code || result.status);
          return;
        }
        if (result?.status === "accepted") {
          if (op.action !== "configure") {
            await this.#complete(op, remote);
            return;
          }
          if (result.result?.length) {
            const receipt = fromBinary(ConfiguredPluginSchema, result.result);
            if (receipt.instance !== op.instance || receipt.sessionId !== op.sessionId) return;
            await this.#complete(op, remote, receipt);
            return;
          }
        }
      }
      const entry = await this.refreshDetail(
        op.networkId,
        op.nodeId,
        op.instance,
        remote,
        opScope(op),
        { timeoutMs: ms },
      );
      if (!checking()) return;
      const detail = entry.detail;
      if (entry.status !== "ready" || entry.refreshing || detail?.plugin?.id !== op.instance) {
        op.checkStatus = "failed";
        return;
      }
      if (op.action === "configure") {
        const config = detail.config;
        const generation = detail.plugin.generation;
        const sent = op.submitted;
        if (config && sent && matchesSubmission(sent, config)) {
          this.#acceptConfig(op, config, generation);
          return;
        }
        if (
          config &&
          sent &&
          (config.revision !== sent.expectedRevision ||
            config.parentRevision !== sent.parentRevision ||
            config.schemaRevision !== sent.schemaRevision ||
            generation !== sent.generation)
        ) {
          op.phase = "conflict";
          op.submitted = undefined;
          return;
        }
      } else if (reached(op, detail)) {
        op.phase = "accepted";
        void this.refreshList(op.networkId, op.nodeId, remote);
        return;
      }
      op.reviewedState = true;
      op.checkStatus = "missing";
    } catch {
      if (checking()) op.checkStatus = "failed";
    } finally {
      if (this.#ops.get(key) === op) {
        if (checking()) {
          op.phase = "uncertain";
          op.checkStatus ??= "failed";
        }
        op.updatedAt = Date.now();
        this.#notify();
      }
    }
  }

  async #readOutcome(op: InternalOp, remote: PluginRemote, id: Uint8Array, ms: number) {
    const missing = (cause: unknown) => {
      if (cause instanceof Failure && cause.code === "not_found") return undefined;
      throw cause;
    };
    // Only local configuration commands are indexed by plugin.op.
    if (op.action === "configure") {
      const result = await readWithin((sig) => readPluginOp(remote, { commandId: id }, sig), {
        ms,
      }).catch(missing);
      if (result?.method && result.method !== "plugin.configure") throw new Error("Wrong command");
      if (result && result.status !== "unknown") return result;
      if (this.#ops.get(op.key) !== op || op.phase !== "checking") return;
    }
    const wire = await readWithin(() => remote.outcome(id), { ms }).catch(missing);
    if (!wire) return;
    return {
      status: wire.state,
      code: wire.state === "rejected" ? wire.message : "",
      result: wire.state === "accepted" ? wire.result : undefined,
    };
  }
}
