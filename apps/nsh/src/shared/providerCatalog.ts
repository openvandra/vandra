import {
  ApiIcon,
  ChatGptIcon,
  ClaudeIcon,
  DeepseekIcon,
  KimiAiIcon,
  RouteIcon,
} from "@hugeicons/core-free-icons";
import {
  type Agent,
  type CatalogProvider,
  type Provider,
  type ProviderCatalog,
  ProviderKind,
} from "@vandra/app";

// ProviderPreset is a kind of provider to set up: a Claude account, or a
// provider the Node's model catalog describes.
export type ProviderPreset = {
  // id is "claude" for an account, else the catalog's provider id.
  id: string;
  name: string;
  kind: ProviderKind;
  icon: typeof ApiIcon;
  catalog?: CatalogProvider;
};

const accountPreset: ProviderPreset = {
  id: "claude",
  name: "Claude account",
  kind: ProviderKind.ACCOUNT,
  icon: ClaudeIcon,
};

// icons are the marks of the catalogued providers that have one.
const icons: Record<string, typeof ApiIcon> = {
  anthropic: ClaudeIcon,
  openai: ChatGptIcon,
  openrouter: RouteIcon,
  deepseek: DeepseekIcon,
  moonshot: KimiAiIcon,
};

// catalogPresets are what can be set up: a Claude account where an agent
// can use one, or one is set up, and every provider of the catalog.
export function catalogPresets(
  catalog: ProviderCatalog | undefined,
  agents: Agent[],
  providers: Provider[],
): ProviderPreset[] {
  const account =
    agents.some((a) => a.claudeAccount) || providers.some((p) => p.kind === ProviderKind.ACCOUNT);
  return [
    ...(catalog?.providers ?? []).map((p) => ({
      id: p.id,
      name: p.name || p.id,
      kind: ProviderKind.ENDPOINT,
      icon: icons[p.id] ?? ApiIcon,
      catalog: p,
    })),
    ...(account ? [accountPreset] : []),
  ];
}
