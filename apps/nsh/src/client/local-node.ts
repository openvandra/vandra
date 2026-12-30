import type { PairTarget } from "@openvandra/keywire/nodekit";
import type { EndpointPolicy } from "./endpoint.ts";
import type { NearbyNode } from "./nearby.ts";
import { localNode, readProbe } from "./node-probe.ts";
import { PasswordRequired } from "./pair-address.ts";

export const LOCAL_NODE_ADDRESS = localNode;
export const LOCAL_PROBE_TIMEOUT_MS = 800;
export const LOCAL_PROBE_MAX_TIMEOUT_MS = 5000;
export const LOCAL_PROBE_MAX_BYTES = 64 * 1024;
export const LOCAL_PROBE_POLL_MS = 3000;

export interface LocalNode {
  network: string;
  key: string;
  name: string;
  networkName: string;
  address: string;
  password: boolean;
}

export type OnboardingMode =
  | { kind: "pair-only" }
  | { kind: "saved-network" }
  | { kind: "local-node"; node: LocalNode }
  | { kind: "fresh" };

const hexKey = (value: unknown): value is string =>
  typeof value === "string" && /^[a-f0-9]{64}$/.test(value);

const toHex = (bytes: Uint8Array): string =>
  Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");

const fromHex = (hex: string): Uint8Array<ArrayBuffer> =>
  Uint8Array.from(hex.match(/../g)!, (pair) => Number.parseInt(pair, 16));

const clean = (value: unknown): string =>
  typeof value === "string"
    ? Array.from(value)
        .filter((c) => c.charCodeAt(0) >= 32 && !(c.charCodeAt(0) >= 127 && c.charCodeAt(0) <= 159))
        .join("")
        .trim()
        .slice(0, 64)
    : "";

/** Accepts only an explicit IPv4 loopback address with a non-zero port. */
export function parseLoopbackAddress(address: string): string | undefined {
  const match = /^127\.0\.0\.1:(\d{1,5})$/.exec(address);
  if (!match) return undefined;
  const port = Number(match[1]);
  if (!Number.isInteger(port) || port < 1 || port > 65535) return undefined;
  return `127.0.0.1:${port}`;
}

export type LocalProbeResult = LocalNode | "timeout" | "incomplete" | undefined;

export interface ProbeLocalNodeOptions {
  address?: string;
  timeoutMs?: number;
  fetch?: typeof fetch;
  signal?: AbortSignal;
}

/**
 * Probes loopback HTTP `/vandra` to detect a running Vandra Node on this Mac.
 * A deadline leaves the result unknown, even if it expires while reading
 * the response body. It is unsafe to infer that the port is unused.
 */
export async function probeLocalNode(
  options: ProbeLocalNodeOptions = {},
): Promise<LocalProbeResult> {
  const address = parseLoopbackAddress(options.address ?? LOCAL_NODE_ADDRESS);
  if (!address) return undefined;
  if (options.signal?.aborted) return undefined;

  const rawTimeout = options.timeoutMs ?? LOCAL_PROBE_TIMEOUT_MS;
  const timeoutMs = Math.min(Math.max(1, Math.floor(rawTimeout)), LOCAL_PROBE_MAX_TIMEOUT_MS);
  const fetcher = options.fetch ?? globalThis.fetch;
  if (typeof fetcher !== "function") return "timeout";

  const controller = new AbortController();
  const onAbort = () => controller.abort();
  options.signal?.addEventListener("abort", onAbort, { once: true });
  let timedOut = false;
  let reading = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeoutPromise = new Promise<"timeout">((resolve) => {
    timer = setTimeout(() => {
      timedOut = true;
      controller.abort();
      resolve("timeout");
    }, timeoutMs);
  });

  try {
    const response = await Promise.race([
      fetcher(`http://${address}/vandra`, {
        signal: controller.signal,
        redirect: "error",
        cache: "no-store",
      }),
      timeoutPromise,
    ]);
    if (response === "timeout" || timedOut) return "timeout";
    if (!response.ok) return undefined;
    if (!response.body) return "incomplete";
    reading = true;

    const reader = response.body.getReader();
    const chunks: Uint8Array[] = [];
    let size = 0;
    try {
      for (;;) {
        const next = await Promise.race([reader.read(), timeoutPromise]);
        if (next === "timeout" || timedOut) return "timeout";
        if (next.done) break;
        size += next.value.length;
        if (size > LOCAL_PROBE_MAX_BYTES) return undefined;
        chunks.push(next.value);
      }
    } finally {
      void reader.cancel().catch(() => {});
    }

    reading = false;
    const bytes = new Uint8Array(size);
    let offset = 0;
    for (const chunk of chunks) {
      bytes.set(chunk, offset);
      offset += chunk.length;
    }
    const text = new TextDecoder().decode(bytes).trim();
    let body: ReturnType<typeof JSON.parse>;
    try {
      body = JSON.parse(text);
    } catch {
      // A closed connection can end a truncated reply without a read error.
      return !text || text.startsWith("{") ? "incomplete" : undefined;
    }
    const reply = readProbe(body);
    if (!reply) return undefined;
    // A Node may identify itself without advertising pairing details.
    // Keep rejecting a supplied but invalid key or name as before.
    const probed = reply.node;
    if (!probed) {
      const node = body.node;
      if (node?.network == null || node.key == null || node.name == null) return "incomplete";
      return undefined;
    }
    const name = clean(probed.name);
    if (!name) return undefined;
    return {
      network: toHex(probed.network),
      key: toHex(probed.key),
      name,
      networkName: clean(probed.networkName ?? ""),
      address,
      password: probed.password === true,
    };
  } catch {
    return timedOut ? "timeout" : reading ? "incomplete" : undefined;
  } finally {
    if (timer !== undefined) clearTimeout(timer);
    options.signal?.removeEventListener("abort", onAbort);
  }
}

/**
 * Builds a standard pairing target for a discovered local Node.
 * Discovery is only a hint: no invite secret is populated, so pairing always
 * goes through keywire's normal Noise handshake and Node confirmation/password.
 */
export function localNodeTarget(
  node: LocalNode,
  policy: EndpointPolicy,
  password?: string,
): PairTarget & { loopback: true } {
  const address = parseLoopbackAddress(node.address);
  if (!address || !hexKey(node.network) || !hexKey(node.key)) {
    throw new Error("Invalid local Node.");
  }
  if (password && new TextEncoder().encode(password).length > 128) {
    throw new Error("Password exceeds 128 bytes.");
  }
  if (node.password && !password) throw new PasswordRequired();
  return {
    loopback: true,
    network: fromHex(node.network),
    node: fromHex(node.key),
    url: `ws://${address}/ws`,
    data: new TextEncoder().encode(
      JSON.stringify({
        os: policy,
        ...(node.password && password ? { password } : {}),
      }),
    ),
  };
}

/**
 * Determines the first-launch onboarding mode in the client layer so the UI
 * only renders the resulting state.
 */
export function onboardingMode(input: {
  hasHelper: boolean;
  hasOwnNetwork: boolean;
  localNode?: LocalNode;
}): OnboardingMode {
  if (!input.hasHelper) return { kind: "pair-only" };
  if (input.hasOwnNetwork) return { kind: "saved-network" };
  if (input.localNode) return { kind: "local-node", node: input.localNode };
  return { kind: "fresh" };
}

/**
 * Returns whether starting a new Network requires explicit confirmation
 * because a local Node is currently detected or was already seen during this
 * creation flow.
 */
export function shouldConfirmNewNetwork(input: {
  hasOwnNetwork: boolean;
  localNode?: LocalNode;
  sawLocal: boolean;
}): boolean {
  if (input.hasOwnNetwork) return false;
  return Boolean(input.localNode) || input.sawLocal;
}

/**
 * Returns whether the local-node card currently requires a password input:
 * only while the discovered Node advertises password protection and a prompt
 * has been requested.
 */
export function localNeedsPassword(node: LocalNode | undefined, prompted: boolean): boolean {
  return Boolean(node?.password) && prompted;
}

/** Removes nearby LAN entries that refer to the already-surfaced local Node. */
export function dedupeNearbyWithLocal(
  nearby: readonly NearbyNode[],
  local?: LocalNode,
): NearbyNode[] {
  if (!local) return [...nearby];
  return nearby.filter((node) => node.network !== local.network);
}

const sameLocalNode = (a?: LocalNode, b?: LocalNode): boolean =>
  a === b ||
  (!!a &&
    !!b &&
    a.network === b.network &&
    a.key === b.key &&
    a.name === b.name &&
    a.networkName === b.networkName &&
    a.address === b.address &&
    a.password === b.password);

/**
 * Polls the loopback probe while unpaired so a local Node started later
 * appears automatically, with non-overlapping bounded probes and clean stop.
 */
export class LocalNodeMonitor {
  #current: LocalNode | undefined;
  #running = false;
  #stopped = false;
  #settled = false;
  #initialPromise: Promise<LocalProbeResult> | undefined;
  #inFlight: Promise<LocalProbeResult> | undefined;
  #abort: AbortController | undefined;
  #timer: ReturnType<typeof setInterval> | undefined;
  readonly #probe: (signal: AbortSignal) => Promise<LocalProbeResult>;
  readonly #onChange: (node: LocalNode | undefined) => void;
  readonly #pollMs: number;
  readonly #shouldPoll: () => boolean;

  constructor(options: {
    probe: (signal: AbortSignal) => Promise<LocalProbeResult>;
    onChange: (node: LocalNode | undefined) => void;
    pollMs?: number;
    shouldPoll?: () => boolean;
  }) {
    this.#probe = options.probe;
    this.#onChange = options.onChange;
    this.#pollMs = Math.max(10, options.pollMs ?? LOCAL_PROBE_POLL_MS);
    this.#shouldPoll = options.shouldPoll ?? (() => true);
  }

  get current(): LocalNode | undefined {
    return this.#current;
  }

  get settled(): boolean {
    return this.#settled;
  }

  start(): void {
    if (this.#stopped || this.#running) return;
    this.#running = true;
    this.#initialPromise = this.refresh();
    this.#timer = setInterval(() => {
      if (!this.#stopped && this.#shouldPoll()) void this.refresh();
    }, this.#pollMs);
  }

  async waitForInitialProbe(): Promise<LocalProbeResult> {
    if (this.#stopped || !this.#shouldPoll()) return this.#current;
    if (this.#settled) return this.#current;
    if (this.#initialPromise) return this.#initialPromise;
    this.#initialPromise = this.refresh();
    return this.#initialPromise;
  }

  refresh(): Promise<LocalProbeResult> {
    if (this.#stopped || !this.#shouldPoll()) return Promise.resolve(this.#current);
    if (this.#inFlight) return this.#inFlight;
    const controller = new AbortController();
    this.#abort = controller;
    const task = (async (): Promise<LocalProbeResult> => {
      try {
        const next = await this.#probe(controller.signal);
        if (this.#stopped || controller.signal.aborted || !this.#shouldPoll()) {
          return this.#current;
        }
        if (typeof next === "string") return next;
        if (!sameLocalNode(this.#current, next)) {
          this.#current = next;
          this.#onChange(next);
        }
        return this.#current;
      } catch {
        return this.#current ?? "timeout";
      } finally {
        this.#settled = true;
        if (this.#abort === controller) {
          this.#abort = undefined;
          this.#inFlight = undefined;
        }
      }
    })();
    this.#inFlight = task;
    return task;
  }

  stop(): void {
    if (this.#stopped) return;
    this.#stopped = true;
    this.#running = false;
    this.#settled = true;
    if (this.#timer !== undefined) {
      clearInterval(this.#timer);
      this.#timer = undefined;
    }
    this.#abort?.abort();
    this.#abort = undefined;
  }
}
