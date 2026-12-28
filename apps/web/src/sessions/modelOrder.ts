import type { ProviderModelMeta } from "@vandra/app";

export type MakerKey =
  | "anthropic"
  | "openai"
  | "google"
  | "deepseek"
  | "xai"
  | "qwen"
  | "moonshot"
  | "zhipu"
  | "minimax"
  | "mistral"
  | "xiaomi"
  | "meta"
  | "amazon"
  | "bytedance"
  | "nvidia"
  | "other";

export const MAKER_LABELS: Record<MakerKey, string> = {
  anthropic: "Anthropic",
  openai: "OpenAI",
  google: "Google",
  deepseek: "DeepSeek",
  xai: "xAI",
  qwen: "Qwen",
  moonshot: "Moonshot AI",
  zhipu: "Zhipu",
  minimax: "MiniMax",
  mistral: "Mistral",
  xiaomi: "Xiaomi",
  meta: "Meta",
  amazon: "Amazon",
  bytedance: "ByteDance",
  nvidia: "NVIDIA",
  other: "Other",
};

const MAKER_RANK: MakerKey[] = [
  "anthropic",
  "openai",
  "google",
  "deepseek",
  "xai",
  "qwen",
  "moonshot",
  "zhipu",
  "minimax",
  "mistral",
  "xiaomi",
  "meta",
  "amazon",
  "bytedance",
  "nvidia",
  "other",
];

const MAKER_SET = new Set<string>(MAKER_RANK);
const FREE_WORD = /(^|[^a-z])free($|[^a-z])/i;

// isFreeModelId reports whether id names a free model (":free", "-free", etc.).
export function isFreeModelId(id: string): boolean {
  return FREE_WORD.test(id);
}

// isFreeModel uses authoritative modelwire observed/catalog pricing when
// available, falling back to the id word heuristic only when unpriced.
export function isFreeModel(id: string, meta?: ProviderModelMeta): boolean {
  if (meta && (meta.free || meta.price !== "")) return meta.free;
  return isFreeModelId(id);
}

// formatContextWindow formats a token count compactly (e.g. 200000 -> "200K", 1048576 -> "1M").
export function formatContextWindow(tokens?: bigint | number): string {
  const n = typeof tokens === "bigint" ? Number(tokens) : (tokens ?? 0);
  if (!Number.isFinite(n) || n <= 0) return "";
  if (n >= 1_000_000) {
    const m = n / 1_000_000;
    const rounded = Math.abs(m - Math.round(m)) < 0.06 ? String(Math.round(m)) : m.toFixed(1);
    return `${rounded}M`;
  }
  if (n >= 1_000) {
    return `${Math.round(n / 1_000)}K`;
  }
  return String(n);
}

// makerOfModel classifies a model id into its canonical maker group, preferring
// authoritative modelwire catalog/upstream publisher metadata when available.
export function makerOfModel(id: string, meta?: ProviderModelMeta): MakerKey {
  const pub = meta?.publisher;
  if (pub && MAKER_SET.has(pub)) return pub as MakerKey;
  const s = id.toLowerCase();
  const base = s.includes("/") ? s.slice(s.lastIndexOf("/") + 1) : s;
  if (s.includes("anthropic/") || base.startsWith("claude")) return "anthropic";
  if (
    s.includes("openai/") ||
    /^gpt(?:[-._\d]|$)/.test(base) ||
    /^o[1-9](?:[-._]|$)/.test(base) ||
    base.startsWith("chatgpt") ||
    base.startsWith("codex")
  ) {
    return "openai";
  }
  if (s.includes("google/") || base.startsWith("gemini") || base.startsWith("gemma")) {
    return "google";
  }
  if (s.includes("deepseek/") || base.startsWith("deepseek")) return "deepseek";
  if (s.includes("x-ai/") || s.includes("xai/") || base.startsWith("grok")) return "xai";
  if (s.includes("qwen/") || base.startsWith("qwen") || base.startsWith("qwq")) return "qwen";
  if (s.includes("moonshot/") || base.startsWith("kimi") || base.startsWith("moonshot")) {
    return "moonshot";
  }
  if (s.includes("z-ai/") || s.includes("zhipu/") || base.startsWith("glm")) return "zhipu";
  if (s.includes("minimax/") || base.startsWith("minimax")) return "minimax";
  if (
    s.includes("mistralai/") ||
    base.startsWith("mistral") ||
    base.startsWith("codestral") ||
    base.startsWith("devstral") ||
    base.startsWith("pixtral") ||
    base.startsWith("ministral")
  ) {
    return "mistral";
  }
  if (s.includes("xiaomi/") || base.startsWith("mimo")) return "xiaomi";
  if (s.includes("meta-llama/") || base.startsWith("llama")) return "meta";
  if (s.includes("amazon/") || base.startsWith("nova")) return "amazon";
  if (s.includes("bytedance/") || base.startsWith("doubao") || base.startsWith("seed")) {
    return "bytedance";
  }
  if (s.includes("nvidia/") || base.startsWith("nemotron")) return "nvidia";
  return "other";
}

interface ParsedVersion {
  v: number[];
  snap: string;
  pre: boolean;
}

const NUM_RE = /^\d+(?:\.\d+)*$/;
const TAIL_RE = /^([a-z][a-z.]*?[a-z])(\d+(?:\.\d+)*)$|^([a-z])(\d+(?:\.\d+)*)$/;
const HEAD_RE = /^(\d+(?:\.\d+)*)([a-z]+)$/;
const SIZE_RE = /^(?:[a-z]?\d+(?:\.\d+)?|\d+x\d+(?:\.\d+)?)[bmkte]$/;
const PREVIEW_WORDS = new Set(["preview", "exp", "experimental", "beta", "alpha"]);
const versionCache = new Map<string, ParsedVersion>();

function parseVersion(name: string): ParsedVersion {
  const cached = versionCache.get(name);
  if (cached) return cached;
  const words = name
    .toLowerCase()
    .trim()
    .split(/[-_/:@[\]\s]+/);
  const isSnap: boolean[] = [];
  words.forEach((w, i) => {
    if (/^\d+$/.test(w) && (w.length >= 4 || (w.length >= 2 && w[0] === "0"))) isSnap[i] = true;
  });
  words.forEach((w, i) => {
    if (
      !isSnap[i] &&
      /^\d\d$/.test(w) &&
      (isSnap[i - 1] || /^(?:19|20)\d\d$/.test(words[i + 1] ?? ""))
    ) {
      isSnap[i] = true;
    }
  });
  const parsed: ParsedVersion = { v: [], snap: "", pre: false };
  const addNums = (s: string) => {
    for (const part of s.split(".")) parsed.v.push(Number.parseInt(part, 10) || 0);
  };
  words.forEach((w, i) => {
    if (!w || w === "latest") return;
    if (isSnap[i]) {
      parsed.snap += (parsed.snap ? "-" : "") + w;
      return;
    }
    if (PREVIEW_WORDS.has(w)) {
      parsed.pre = true;
      return;
    }
    if (NUM_RE.test(w)) {
      addNums(w);
      return;
    }
    if (SIZE_RE.test(w)) return;
    const tail = TAIL_RE.exec(w);
    if (tail) {
      addNums(tail[2] || tail[4] || "");
      return;
    }
    const head = HEAD_RE.exec(w);
    if (head) addNums(head[1] || "");
  });
  versionCache.set(name, parsed);
  return parsed;
}

// compareModelVersions returns < 0 when a is newer than b: higher version
// numbers first, stable releases before previews, aliases before dated
// snapshots, newer snapshots before older ones, and newer observed/catalog
// release timestamps before older ones.
export function compareModelVersions(
  aId: string,
  bId: string,
  metaMap?: Record<string, ProviderModelMeta>,
): number {
  const a = parseVersion(aId);
  const b = parseVersion(bId);
  const minLen = Math.min(a.v.length, b.v.length);
  for (let i = 0; i < minLen; i++) {
    if (a.v[i] !== b.v[i]) return (b.v[i] ?? 0) - (a.v[i] ?? 0);
  }
  if (a.v.length !== b.v.length) return b.v.length - a.v.length;
  if (a.pre !== b.pre) return a.pre ? 1 : -1;
  if (Boolean(a.snap) !== Boolean(b.snap)) return a.snap ? 1 : -1;
  if (a.snap !== b.snap) return a.snap > b.snap ? -1 : 1;
  const aCreated = metaMap?.[aId]?.createdMs ?? 0n;
  const bCreated = metaMap?.[bId]?.createdMs ?? 0n;
  if (aCreated !== bCreated) return bCreated > aCreated ? 1 : -1;
  return aId.localeCompare(bId, undefined, { numeric: true, sensitivity: "base" });
}

export function sortModelsByMaker<T extends { id: string }>(
  items: readonly T[],
  metaMap?: Record<string, ProviderModelMeta>,
): T[] {
  return [...items].sort((a, b) => {
    const ma = makerOfModel(a.id, metaMap?.[a.id]);
    const mb = makerOfModel(b.id, metaMap?.[b.id]);
    if (ma !== mb) return MAKER_RANK.indexOf(ma) - MAKER_RANK.indexOf(mb);
    if (ma === "other") {
      const aCreated = metaMap?.[a.id]?.createdMs ?? 0n;
      const bCreated = metaMap?.[b.id]?.createdMs ?? 0n;
      if (aCreated !== bCreated) return bCreated > aCreated ? 1 : -1;
      return a.id.localeCompare(b.id, undefined, { numeric: true, sensitivity: "base" });
    }
    return compareModelVersions(a.id, b.id, metaMap);
  });
}

export function groupModelsByMaker<T extends { id: string }>(
  items: readonly T[],
  metaMap?: Record<string, ProviderModelMeta>,
): { maker: MakerKey; label: string; items: T[] }[] {
  const sorted = sortModelsByMaker(items, metaMap);
  const out: { maker: MakerKey; label: string; items: T[] }[] = [];
  for (const item of sorted) {
    const maker = makerOfModel(item.id, metaMap?.[item.id]);
    const last = out.at(-1);
    if (!last || last.maker !== maker) {
      out.push({ maker, label: MAKER_LABELS[maker], items: [item] });
    } else {
      last.items.push(item);
    }
  }
  return out;
}

// sortModelIdsNewestFirst keeps makers in first-seen order (preserving upstream
// family appearance order in the model picker) while sorting models newest
// version first within each maker.
export function sortModelIdsNewestFirst(
  ids: readonly string[],
  metaMap?: Record<string, ProviderModelMeta>,
): string[] {
  const byMaker = new Map<MakerKey, string[]>();
  for (const id of ids) {
    const maker = makerOfModel(id, metaMap?.[id]);
    const bucket = byMaker.get(maker);
    if (bucket) bucket.push(id);
    else byMaker.set(maker, [id]);
  }
  const out: string[] = [];
  for (const [maker, bucket] of byMaker) {
    if (maker === "other") {
      bucket.sort((a, b) => {
        const aCreated = metaMap?.[a]?.createdMs ?? 0n;
        const bCreated = metaMap?.[b]?.createdMs ?? 0n;
        if (aCreated !== bCreated) return bCreated > aCreated ? 1 : -1;
        return a.localeCompare(b, undefined, { numeric: true, sensitivity: "base" });
      });
    } else {
      bucket.sort((a, b) => compareModelVersions(a, b, metaMap));
    }
    out.push(...bucket);
  }
  return out;
}

export type CompiledPattern =
  | { ok: true; match: (id: string, meta?: ProviderModelMeta) => boolean }
  | { ok: false };

function escapeRegex(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

// compileModelPattern matches backend compileModelPattern: optional "free:"
// prefix, then either "re:<regex>" or a case-insensitive glob with "*".
export function compileModelPattern(raw: string): CompiledPattern {
  let s = raw.trim();
  if (!s || s.length > 128) return { ok: false };
  let freeOnly = false;
  if (s.toLowerCase().startsWith("free:")) {
    freeOnly = true;
    s = s.slice(5).trim();
    if (!s) return { ok: false };
  }
  let re: RegExp;
  try {
    if (s.toLowerCase().startsWith("re:")) {
      const body = s.slice(3).trim();
      if (!body) return { ok: false };
      re = new RegExp(body, "i");
    } else {
      const expr = `^${s.split("*").map(escapeRegex).join(".*")}$`;
      re = new RegExp(expr, "i");
    }
  } catch {
    return { ok: false };
  }
  return {
    ok: true,
    match: (id: string, meta?: ProviderModelMeta) =>
      (!freeOnly || isFreeModel(id, meta)) && re.test(id),
  };
}

export function patternMatchedIds(
  patterns: readonly string[],
  ids: readonly string[],
  metaMap?: Record<string, ProviderModelMeta>,
): Set<string> {
  const matchers: ((id: string, meta?: ProviderModelMeta) => boolean)[] = [];
  for (const p of patterns) {
    const c = compileModelPattern(p);
    if (c.ok) matchers.push(c.match);
  }
  const out = new Set<string>();
  if (matchers.length === 0) return out;
  for (const id of ids) {
    const meta = metaMap?.[id];
    if (matchers.some((fn) => fn(id, meta))) out.add(id);
  }
  return out;
}

const SEEN_STORAGE_KEY = "vandra.providerModelsSeen";

function readSeenMap(): Record<string, string[]> {
  try {
    const raw = globalThis.localStorage?.getItem(SEEN_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? (parsed as Record<string, string[]>) : {};
  } catch {
    return {};
  }
}

function writeSeenMap(next: Record<string, string[]>): void {
  try {
    globalThis.localStorage?.setItem(SEEN_STORAGE_KEY, JSON.stringify(next));
  } catch {
    // Ignore storage errors in restricted environments.
  }
}

// markModelsSeen records the current upstream model ids as seen for providerId.
export function markModelsSeen(providerId: string, ids: readonly string[]): void {
  if (!providerId || ids.length === 0) return;
  const map = readSeenMap();
  map[providerId] = [...new Set(ids)];
  writeSeenMap(map);
}

// freshModelIds returns model ids that appeared upstream since the user last
// saw or saved this provider's model list. On first visit, initializes the
// baseline and returns an empty set.
export function freshModelIds(providerId: string, ids: readonly string[]): Set<string> {
  if (!providerId || ids.length === 0) return new Set();
  const map = readSeenMap();
  const prev = map[providerId];
  if (!prev) {
    map[providerId] = [...new Set(ids)];
    writeSeenMap(map);
    return new Set();
  }
  const seen = new Set(prev);
  return new Set(ids.filter((id) => !seen.has(id)));
}
