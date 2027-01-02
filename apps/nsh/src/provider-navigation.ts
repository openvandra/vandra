import { type ProviderCatalog, ProviderKind } from "@vandra/app";
import { cleanup, computed, effect, signal } from "nsh";
import type { AreaSection } from "./area-navigation.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { accessLost } from "./client/settings-mirrors.ts";
import { providerAgentMark, providerVendorMark } from "./ProviderMark.tsx";
import { vendorForProvider } from "./shared/vendor.ts";
import { sharedText } from "./views/messages.ts";
import { providerPresets, providerSections } from "./views/providerSections.ts";

export type ProviderAdminUIState = {
  available: boolean;
  pluginId: string;
  canOpen: boolean;
};

export function providerNavigation(props: {
  client: NativeClient;
  snapshot: () => Snapshot;
  active: () => boolean;
  own: () => boolean;
  console: () => boolean;
  selected: () => string | undefined;
  onConsole: () => void;
  onOwn: () => void;
  onProvider: (id: string) => void;
  onPreset: (id: string, agent?: string) => void;
  onAdminUI?: (info: ProviderAdminUIState | undefined) => void;
  onError: (error: string) => void;
}): () => AreaSection[] {
  const providerCatalog = signal<ProviderCatalog | undefined>(undefined);
  const adminUI = signal<ProviderAdminUIState | undefined>(undefined);
  const adminUIResolved = signal(false);
  let node = "";
  effect(() => {
    const state = props.snapshot();
    const key = JSON.stringify([state.networkId, state.nodeId]);
    if (key !== node) {
      node = key;
      providerCatalog.set(undefined);
      adminUI.set(undefined);
      adminUIResolved.set(false);
      props.onAdminUI?.(undefined);
    }
  });
  const adminUIScope = computed(() => {
    const state = props.snapshot();
    if (!state.connected || !props.active()) return undefined;
    const status = props.client.writesFor(["provider.adminUI"]);
    return JSON.stringify([state.networkId, state.nodeId, status]);
  });
  effect(() => {
    const scope = adminUIScope();
    if (!scope) return;
    const [, , status] = JSON.parse(scope) as [string, string, string];
    if (status === "checking") return;
    if (status !== "allowed") {
      adminUI.set({ available: false, pluginId: "", canOpen: false });
      adminUIResolved.set(true);
      props.onAdminUI?.(undefined);
      return;
    }
    let cancelled = false;
    void props.client
      .providerAdminUI()
      .then((res) => {
        if (cancelled) return;
        const next: ProviderAdminUIState = {
          available: res.available,
          pluginId: res.pluginId,
          canOpen: res.canOpen,
        };
        adminUI.set(next);
        adminUIResolved.set(true);
        props.onAdminUI?.(next.available ? next : undefined);
      })
      .catch(() => {
        if (cancelled) return;
        adminUI.set({ available: false, pluginId: "", canOpen: false });
        adminUIResolved.set(true);
        props.onAdminUI?.(undefined);
      });
    cleanup(() => {
      cancelled = true;
    });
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
    if (!props.active() || props.own() || props.console() || props.selected()) return;
    if (!adminUIResolved()) return;
    if (adminUI()?.available) {
      props.onConsole();
      return;
    }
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
  const mark = (id: string) =>
    vendorForProvider(id) ? { mark: providerVendorMark(id) } : { icon: "Api" as const };
  return () => [
    ...(adminUI()?.available
      ? [
          {
            items: [
              {
                id: "console",
                label: sharedText("providers.console"),
                icon: "SlidersHorizontal" as const,
                current: props.console(),
                onSelect: props.onConsole,
              },
            ],
          },
        ]
      : []),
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
            ? { mark: providerAgentMark(provider.agent) }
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
        ...(preset.agent ? { mark: providerAgentMark(preset.agent) } : mark(preset.id)),
        disabled: !props.snapshot().connected,
        onSelect: () => props.onPreset(preset.id, preset.agent),
      })),
    },
  ];
}
