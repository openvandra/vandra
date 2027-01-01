import type { IconName } from "agentui/native";

export type PluginGroupKey =
  | "assistants"
  | "text"
  | "automation"
  | "routing"
  | "approvals"
  | "signin"
  | "other";

export const PLUGIN_GROUP_ORDER: readonly PluginGroupKey[] = [
  "assistants",
  "text",
  "automation",
  "routing",
  "approvals",
  "signin",
  "other",
];

const AGENT_IDS = new Set(["claude", "codex", "agy", "agy-acp", "omp", "pi"]);

// Strip ASCII/C1 controls and Unicode bidirectional overrides so plugin-supplied
// strings always render as bounded plain text.
// biome-ignore lint/suspicious/noControlCharactersInRegex: control characters are what this rejects.
const UNSAFE_TEXT = /[\u0000-\u001f\u007f-\u009f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g;

export function sanitizePluginText(value: string | undefined, maxLength = 200): string {
  if (!value) return "";
  const cleaned = value.replace(UNSAFE_TEXT, " ").replace(/\s+/g, " ").trim();
  if (cleaned.length <= maxLength) return cleaned;
  return `${cleaned.slice(0, Math.max(0, maxLength - 1)).trimEnd()}…`;
}

export function pluginGroupOf(id: string, kind: string, category?: string): PluginGroupKey {
  const declared = PLUGIN_GROUP_ORDER.find((key) => key === category);
  if (declared) return declared;
  if (kind === "agent" || AGENT_IDS.has(id)) return "assistants";
  if (kind === "translation" || id === "translate") return "text";
  if (kind === "router" || id === "sticky") return "routing";
  if (kind === "approvals" || id === "dangerous") return "approvals";
  if (kind === "admission" || id === "password" || id === "oidc") return "signin";
  return "other";
}

export function isAgentPlugin(id: string, kind: string): boolean {
  return kind === "agent" || AGENT_IDS.has(id);
}

const pluginIcons: readonly IconName[] = [
  "RotateClockwise",
  "Globe02",
  "CloudServer",
  "Shield01",
  "SecurityCheck",
  "Link01",
  "Robot01",
  "GridView",
];

export function pluginIconOf(id: string, kind: string, icon?: string): IconName {
  const declared = pluginIcons.find((name) => name === icon);
  if (declared) return declared;
  if (id === "translate" || kind === "translation") return "Globe02";
  if (id === "sticky" || kind === "router") return "CloudServer";
  if (id === "dangerous" || kind === "approvals") return "Shield01";
  if (id === "password") return "SecurityCheck";
  if (id === "oidc" || kind === "admission") return "Link01";
  if (isAgentPlugin(id, kind)) return "Robot01";
  return "GridView";
}

export type PluginDescriptionKey =
  | "plugins.desc.claude"
  | "plugins.desc.codex"
  | "plugins.desc.agy"
  | "plugins.desc.agyAcp"
  | "plugins.desc.omp"
  | "plugins.desc.pi"
  | "plugins.desc.sticky"
  | "plugins.desc.dangerous"
  | "plugins.desc.password"
  | "plugins.desc.oidc"
  | "plugins.desc.translate"
  | "plugins.desc.generic";

export function pluginDescriptionKey(id: string, kind: string): PluginDescriptionKey {
  switch (id) {
    case "claude":
      return "plugins.desc.claude";
    case "codex":
      return "plugins.desc.codex";
    case "agy":
      return "plugins.desc.agy";
    case "agy-acp":
      return "plugins.desc.agyAcp";
    case "omp":
      return "plugins.desc.omp";
    case "pi":
      return "plugins.desc.pi";
    case "sticky":
      return "plugins.desc.sticky";
    case "dangerous":
      return "plugins.desc.dangerous";
    case "password":
      return "plugins.desc.password";
    case "oidc":
      return "plugins.desc.oidc";
    case "translate":
      return "plugins.desc.translate";
    default:
      if (kind === "router") return "plugins.desc.sticky";
      if (kind === "approvals") return "plugins.desc.dangerous";
      if (kind === "admission") return "plugins.desc.oidc";
      return "plugins.desc.generic";
  }
}

export function formatTokenCount(tokens: number): string {
  if (!Number.isFinite(tokens)) return "";
  if (tokens === 0) return "0";
  if (Math.abs(tokens) >= 1_000_000 && tokens % 1_000_000 === 0) {
    return `${tokens / 1_000_000}M`;
  }
  if (Math.abs(tokens) >= 1_000 && tokens % 1_000 === 0) {
    return `${tokens / 1_000}k`;
  }
  return tokens.toLocaleString("en-US");
}
