import { ApiIcon } from "@hugeicons/core-free-icons";
import { type ProviderCatalog, ProviderKind } from "@vandra/app";
import { cleanup, computed, effect, signal } from "nsh";
import type { AreaSection } from "./area-navigation.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { accessLost } from "./client/settings-mirrors.ts";
import { providerMark } from "./ProviderMark.tsx";
import { agentMark } from "./shared/agent-marks.ts";
import { catalogPresets } from "./shared/providerCatalog.ts";
import { sharedText } from "./views/messages.ts";
import { providerPresets, providerSections } from "./views/providerSections.ts";

export function providerNavigation(props: {
  client: NativeClient;
  snapshot: () => Snapshot;
  active: () => boolean;
  own: () => boolean;
  selected: () => string | undefined;
  onOwn: () => void;
  onProvider: (id: string) => void;
  onPreset: (id: string, agent?: string) => void;
  onError: (error: string) => void;
}): () => AreaSection[] {
  const providerCatalog = signal<ProviderCatalog | undefined>(undefined);
  let node = "";
  effect(() => {
    const state = props.snapshot();
    const key = JSON.stringify([state.networkId, state.nodeId]);
    if (key !== node) {
      node = key;
      providerCatalog.set(undefined);
    }
  });
  const catalogScope = computed(() =>
    props.snapshot().connected && props.active()
      ? JSON.stringify([
          [props.snapshot().networkId, props.snapshot().nodeId],
          [...new Set(props.snapshot().agents.flatMap((agent) => agent.providerDialects))],
        ])
      : undefined,
  );
  effect(() => {
    const scope = catalogScope();
    if (!scope) return;
    const [, dialects] = JSON.parse(scope) as [string, string[]];
    let cancelled = false;
    void props.client
      .providerCatalog(dialects)
      .then((catalog) => {
        if (!cancelled) providerCatalog.set(catalog);
      })
      .catch((cause) => {
        if (!cancelled) {
          if (accessLost(cause)) providerCatalog.set(undefined);
          props.onError(String(cause));
        }
      });
    cleanup(() => {
      cancelled = true;
    });
  });
  effect(() => {
    if (!props.active() || props.own() || props.selected()) return;
    const saved = providerSections(
      props.snapshot().providers,
      providerCatalog()?.providers ?? [],
    )[0]?.providers[0];
    if (saved) props.onProvider(saved.id);
    else if (providerCatalog()) {
      const preset = providerPresets(
        props.snapshot().providers,
        providerCatalog()!.providers,
        props.snapshot().agents,
      )[0];
      if (preset) props.onPreset(preset.id, preset.agent);
    }
  });
  const mark = (id: string) => {
    const preset = catalogPresets(
      providerCatalog(),
      props.snapshot().agents,
      props.snapshot().providers,
    ).find((entry) => entry.id === id);
    return preset && preset.icon !== ApiIcon
      ? { mark: providerMark(preset.icon) }
      : { icon: "Api" as const };
  };
  return () => [
    ...providerSections(props.snapshot().providers, providerCatalog()?.providers ?? []).map(
      (section) => ({
        label:
          section.id === "accounts"
            ? sharedText("providers.accounts")
            : section.id === "services"
              ? sharedText("providers.services")
              : sharedText("providers.compatible"),
        items: section.providers.map((provider) => ({
          id: provider.id,
          label: provider.name || provider.id,
          ...(provider.kind === ProviderKind.AGENT_ACCOUNT
            ? { mark: providerMark(agentMark(provider.agent)) }
            : mark(
                provider.kind === ProviderKind.ACCOUNT
                  ? "claude"
                  : provider.target?.target.case === "catalog"
                    ? provider.target.target.value.provider
                    : "endpoint",
              )),
          current: !props.own() && props.selected() === provider.id,
          onSelect: () => {
            props.onProvider(provider.id);
          },
        })),
      }),
    ),
    {
      label: "Own configuration",
      items: [
        {
          id: "own",
          label: props.snapshot().nodeName,
          icon:
            props.snapshot().nodeOS === "macos" || props.snapshot().nodeOS === "ios"
              ? ("Apple" as const)
              : ("Computer" as const),
          current: props.own(),
          onSelect: props.onOwn,
        },
      ],
    },
    {
      label: sharedText("providers.add"),
      items: providerPresets(
        props.snapshot().providers,
        providerCatalog()?.providers ?? [],
        props.snapshot().agents,
      ).map((preset) => ({
        id: `preset:${preset.id}`,
        label: preset.agent
          ? sharedText("providers.agentAccountName").replace("{agent}", preset.name)
          : preset.id === "endpoint"
            ? "Compatible endpoint"
            : preset.name,
        ...(preset.agent ? { mark: providerMark(agentMark(preset.agent)) } : mark(preset.id)),
        disabled: !props.snapshot().connected,
        onSelect: () => props.onPreset(preset.id, preset.agent),
      })),
    },
  ];
}
