// Vendor identifies an AI model or provider maker for brand iconography.
export type Vendor =
  | "alibaba"
  | "amazon"
  | "anthropic"
  | "bytedance"
  | "deepseek"
  | "google"
  | "meta"
  | "minimax"
  | "mistral"
  | "moonshot"
  | "nvidia"
  | "openai"
  | "openrouter"
  | "xai"
  | "zhipu";

// AgentBrand identifies a coding agent's own official brand mark.
export type AgentBrand = "claudecode" | "codex" | "antigravity" | "pi" | "omp";

// AgentHost identifies a terminal/orchestrator host wrapping an agent.
export type AgentHost = "herdr" | "rex";

export type ResolvedAgentBrand = {
  base?: AgentBrand;
  host?: AgentHost;
  hasBaseId: boolean;
};

const providerVendors: ReadonlyMap<string, Vendor> = new Map([
  ["alibaba", "alibaba"],
  ["amazon", "amazon"],
  ["anthropic", "anthropic"],
  ["bytedance", "bytedance"],
  ["claude", "anthropic"],
  ["deepseek", "deepseek"],
  ["google", "google"],
  ["meta", "meta"],
  ["minimax", "minimax"],
  ["mistral", "mistral"],
  ["moonshot", "moonshot"],
  ["nvidia", "nvidia"],
  ["openai", "openai"],
  ["openrouter", "openrouter"],
  ["xai", "xai"],
  ["zhipu", "zhipu"],
]);

const agentVendors: ReadonlyMap<string, Vendor> = new Map([
  ["claude", "anthropic"],
  ["claudecode", "anthropic"],
  ["claude-code", "anthropic"],
  ["codex", "openai"],
  ["agy", "google"],
  ["agy-acp", "google"],
  ["antigravity", "google"],
]);

const agentBrands: ReadonlyMap<string, AgentBrand> = new Map([
  ["claude", "claudecode"],
  ["claudecode", "claudecode"],
  ["claude-code", "claudecode"],
  ["codex", "codex"],
  ["agy", "antigravity"],
  ["agy-acp", "antigravity"],
  ["antigravity", "antigravity"],
  ["pi", "pi"],
  ["omp", "omp"],
  ["oh-my-pi", "omp"],
]);

const hostLabels: Readonly<Record<AgentHost, string>> = {
  herdr: "Herdr",
  rex: "Rex",
};

const modelPrefixes: readonly [RegExp, Vendor][] = [
  [/^(?:claude|anthropic)(?:[-_./]|$)/, "anthropic"],
  [/^(?:gemini|gemma|imagen|veo|lyria|google)(?:[-_./]|$)/, "google"],
  [/^(?:gpt|chatgpt|o[1-9]|codex|openai)(?:[-_./]|$)/, "openai"],
  [/^deepseek(?:[-_./]|$)/, "deepseek"],
  [/^(?:qwen|qwq|wan|alibaba)(?:[-_./]|$)/, "alibaba"],
  [/^(?:kimi|moonshot)(?:[-_./]|$)/, "moonshot"],
  [/^minimax(?:[-_./]|$)/, "minimax"],
  [/^(?:glm|chatglm|cogview|zhipu)(?:[-_./]|$)/, "zhipu"],
  [/^(?:grok|xai)(?:[-_./]|$)/, "xai"],
  [/^(?:doubao|seed|bytedance)(?:[-_./]|$)/, "bytedance"],
  [/^(?:llama|meta)(?:[-_./]|$)/, "meta"],
  [/^(?:mistral|mixtral|codestral|pixtral|ministral|devstral)(?:[-_./]|$)/, "mistral"],
  [/^(?:nova|titan|amazon)(?:[-_./]|$)/, "amazon"],
  [/^(?:nemotron|nvidia)(?:[-_./]|$)/, "nvidia"],
];

function matchModelSegment(segment: string): Vendor | undefined {
  for (const [pattern, vendor] of modelPrefixes) {
    if (pattern.test(segment)) return vendor;
  }
  return undefined;
}

const HOST_TOKEN = /(?:^|[-_])(herdr|rex)(?=$|[-_0-9])/i;

// parseAgentHost splits an agent id into its base agent id and optional host
// wrapper (e.g. "agy-herdr" -> { baseId: "agy", host: "herdr" },
// "claude-rex" -> { baseId: "claude", host: "rex" }, "herdr" -> { baseId: "", host: "herdr" }).
export function parseAgentHost(id: string | undefined): { baseId: string; host?: AgentHost } {
  if (!id) return { baseId: "" };
  const lower = id.trim().toLowerCase();
  const match = HOST_TOKEN.exec(lower);
  if (!match) return { baseId: lower };
  const host = match[1] as AgentHost;
  const tokens = lower.split(/[-_]+/).filter(Boolean);
  const hostToken = new RegExp(`^${host}\\d*$`);
  const hostIndex = tokens.findIndex((token) => hostToken.test(token));
  const remaining = tokens.filter((token, i) => {
    if (i === hostIndex) return false;
    // Drop numeric instance suffixes that immediately follow the host token (e.g. agy-herdr-2).
    if (i === hostIndex + 1 && /^\d+$/.test(token)) return false;
    return true;
  });
  return { baseId: remaining.join("-"), host };
}

// resolveAgentBrand returns the agent's official brand mark and optional host
// badge so any "<agent>-herdr" or "<agent>-rex" composes both cleanly.
export function resolveAgentBrand(id: string | undefined): ResolvedAgentBrand {
  const { baseId, host } = parseAgentHost(id);
  const base = baseId ? agentBrands.get(baseId) : undefined;
  return { base, host, hasBaseId: baseId.length > 0 };
}

// agentDisplayName formats an agent's visible label, appending " · Herdr" or
// " · Rex" when hosted and not already named in the agent's display name.
export function agentDisplayName(agent: { id: string; name?: string } | string): string {
  const id = typeof agent === "string" ? agent : agent.id;
  const rawName = typeof agent === "string" ? "" : (agent.name ?? "");
  const base = rawName.trim() || id;
  const { host } = parseAgentHost(id);
  if (!host) return base;
  const label = hostLabels[host];
  if (new RegExp(`(?:^|[^a-z])${host}(?:$|[^a-z])`, "i").test(base)) return base;
  return `${base} · ${label}`;
}

// vendorForProvider resolves a catalog provider or preset id to its vendor.
export function vendorForProvider(id: string | undefined): Vendor | undefined {
  if (!id) return undefined;
  const lower = id.toLowerCase();
  if (lower.startsWith("agent-account:")) {
    return vendorForAgent(lower.slice("agent-account:".length));
  }
  return providerVendors.get(lower);
}

// vendorForAgent resolves a Vandra agent id to its primary model-maker vendor.
export function vendorForAgent(id: string | undefined): Vendor | undefined {
  const { baseId } = parseAgentHost(id);
  if (!baseId) return undefined;
  return agentVendors.get(baseId);
}

// vendorForModel resolves a model id (and optional catalog family) to its maker.
export function vendorForModel(modelId: string, family?: string): Vendor | undefined {
  for (const raw of [family, modelId]) {
    if (!raw) continue;
    const normalized = raw.trim().toLowerCase();
    if (!normalized) continue;
    const segments = normalized.split("/").filter(Boolean);
    if (segments.length === 0) continue;
    // Resolve the innermost model name first so routed IDs such as
    // "openrouter/anthropic/claude-sonnet-4" resolve to Anthropic, not OpenRouter.
    const leaf = matchModelSegment(segments[segments.length - 1]!);
    if (leaf) return leaf;
    for (let i = segments.length - 2; i >= 0; i--) {
      const prefix = vendorForProvider(segments[i]);
      if (prefix) return prefix;
    }
  }
  return undefined;
}

// stripTint drops native template-tint utilities (tint-*) from a class list so
// full-colour brand SVGs keep their own colours instead of being tinted monochrome.
export function stripTint(className?: string): string {
  if (!className) return "size-4 shrink-0";
  const kept = className
    .split(/\s+/)
    .filter((token) => token && !token.startsWith("tint-"))
    .join(" ");
  return kept || "size-4 shrink-0";
}
