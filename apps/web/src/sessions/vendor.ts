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

const providerVendors: Record<string, Vendor> = {
  alibaba: "alibaba",
  amazon: "amazon",
  anthropic: "anthropic",
  bytedance: "bytedance",
  claude: "anthropic",
  deepseek: "deepseek",
  google: "google",
  meta: "meta",
  minimax: "minimax",
  mistral: "mistral",
  moonshot: "moonshot",
  nvidia: "nvidia",
  openai: "openai",
  openrouter: "openrouter",
  xai: "xai",
  zhipu: "zhipu",
};

const agentVendors: Record<string, Vendor> = {
  claude: "anthropic",
  codex: "openai",
  agy: "google",
  "agy-acp": "google",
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

// vendorForProvider resolves a catalog provider or preset id to its vendor.
export function vendorForProvider(id: string | undefined): Vendor | undefined {
  if (!id) return undefined;
  const lower = id.toLowerCase();
  if (lower.startsWith("agent-account:")) {
    return vendorForAgent(lower.slice("agent-account:".length));
  }
  return providerVendors[lower];
}

// vendorForAgent resolves a Vandra agent id to its primary brand vendor.
export function vendorForAgent(id: string | undefined): Vendor | undefined {
  if (!id) return undefined;
  return agentVendors[id.toLowerCase()];
}

// vendorForModel resolves a model id (and optional catalog family) to its maker.
export function vendorForModel(modelId: string, family?: string): Vendor | undefined {
  for (const raw of [family, modelId]) {
    if (!raw) continue;
    const normalized = raw.trim().toLowerCase();
    // Handle provider-prefixed ids such as "anthropic/claude-opus-5-5".
    const slash = normalized.indexOf("/");
    if (slash > 0) {
      const prefix = vendorForProvider(normalized.slice(0, slash));
      if (prefix) return prefix;
    }
    const tail = slash >= 0 ? normalized.slice(slash + 1) : normalized;
    for (const [pattern, vendor] of modelPrefixes) {
      if (pattern.test(tail)) return vendor;
    }
  }
  return undefined;
}
