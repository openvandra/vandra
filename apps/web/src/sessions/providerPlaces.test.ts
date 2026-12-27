import { create } from "@bufbuild/protobuf";
import type { CommandOutcome } from "@openvandra/keywire/state";
import {
  AgentSchema,
  ProviderCatalogSchema,
  ProviderKind,
  ProviderSchema,
  ProviderTargetSchema,
} from "@vandra/app";
import { expect, it, vi } from "vitest";
import { catalogPresets } from "./providerCatalog.ts";
import {
  canDiscoverModels,
  discoverForPicker,
  modelRefreshRoute,
  ownOffLabel,
  providerPlaces,
  refreshOwnConfiguration,
} from "./providerPlaces.ts";
import { parseRoute, resolveNode, routeHref } from "./route.ts";

it("only discovers enabled native catalogs outside terminal mode", () => {
  const agent = create(AgentSchema, { ownProvidersSupported: true });
  expect(canDiscoverModels(agent)).toBe(true);
  expect(canDiscoverModels({ ...agent, ownOff: true })).toBe(false);
  expect(canDiscoverModels({ ...agent, terminal: true })).toBe(false);
});

const claude = create(AgentSchema, {
  id: "claude",
  providerDialects: ["anthropic.messages"],
  claudeAccount: true,
});
const catalog = create(ProviderCatalogSchema, {
  providers: [{ id: "anthropic", name: "Anthropic" }],
});
const provider = (id: string, kind: ProviderKind, target?: "anthropic" | "relay") =>
  create(ProviderSchema, {
    id,
    name: id,
    kind,
    dialects: ["anthropic.messages"],
    ...(target === "anthropic"
      ? {
          target: create(ProviderTargetSchema, {
            target: { case: "catalog", value: { provider: "anthropic" } },
          }),
        }
      : target === "relay"
        ? {
            target: create(ProviderTargetSchema, {
              target: { case: "manual", value: { baseUrl: "https://relay.example" } },
            }),
          }
        : {}),
  });
const names = (places: { name: string }[]) => places.map((p) => p.name);

it("lists each provider once, where it belongs, and never a bridge", () => {
  const providers = [
    provider("work", ProviderKind.ACCOUNT),
    provider("mine", ProviderKind.ENDPOINT, "anthropic"),
    provider("relay", ProviderKind.ENDPOINT, "relay"),
    provider("there", ProviderKind.BRIDGE),
  ];
  const places = providerPlaces(providers, catalogPresets(catalog, [claude], providers));
  expect(names(places.services)).toEqual(["mine"]);
  expect(names(places.compatible)).toEqual(["relay"]);
  expect(names(places.accounts)).toEqual(["work"]);
  expect(names(places.add)).not.toContain("Anthropic");
  // Another account can always be added; a service set up is not offered again.
  expect(names(places.add).at(-1)).toBe("Claude account");
});

it("groups local agent accounts under accounts and offers adding another", () => {
  const agy = create(AgentSchema, { id: "agy-acp", name: "Antigravity", agentAccounts: true });
  const local = create(ProviderSchema, {
    id: "work-agy",
    name: "Work",
    kind: ProviderKind.AGENT_ACCOUNT,
    local: true,
    agent: "agy-acp",
  });
  const places = providerPlaces([local], catalogPresets(undefined, [agy], [local]));
  expect(names(places.accounts)).toEqual(["Work"]);
  expect(places.add.map((p) => p.selection)).toContainEqual({ preset: "agent-account:agy-acp" });
});

it("offers only what the Network's agents can use", () => {
  const places = providerPlaces([], catalogPresets(undefined, [], []));
  expect(places.add.map((p) => p.selection)).toEqual([{ preset: "endpoint" }]);
});

it("lists each Node whose agents' own configurations can be turned off, and how many are", () => {
  const able = (id: string, ownOff = false) =>
    create(AgentSchema, { id, providerDialects: ["anthropic.messages"], ownOff });
  const nodes = [
    { key: "a", name: "A", agents: [able("claude", true), able("codex")] },
    { key: "b", name: "B", agents: [create(AgentSchema, { id: "fake" })] },
    { key: "c", name: "C", route: "c", agents: [able("claude", true)] },
  ];
  const own = providerPlaces([], [], nodes).own;
  expect(own.map((p) => p.name)).toEqual(["A", "C"]);
  expect(own.map((p) => ownOffLabel(p.node!))).toEqual(["1 off", "Off"]);
});

it("reaches the host Node's own configuration even before its first model arrives", () => {
  const pi = create(AgentSchema, {
    id: "pi",
    providerDialects: ["openai.responses"],
    ownProvidersSupported: true,
  });
  const entry = "a".repeat(64);
  const host = "b".repeat(64);
  const route = parseRoute(routeHref(modelRefreshRoute(host, [claude, pi])!, entry));
  expect(route.kind === "providers" && route.selection).toEqual({ own: true });
  expect(resolveNode(route.node, [entry, host], entry)).toBe(host);
  expect(modelRefreshRoute(undefined, [pi])).toBeUndefined();
  expect(modelRefreshRoute(host, [claude])).toBeUndefined();
  expect(modelRefreshRoute(host, [{ ...pi, providerDialects: [] }])).toBeUndefined();
});

it("asks the selected agent for extension models only after its own refresh is accepted", async () => {
  const pi = create(AgentSchema, { id: "pi", ownProvidersSupported: true });
  const command = vi.fn().mockResolvedValue({ accepted: true });
  await refreshOwnConfiguration({ command }, claude);
  expect(command.mock.calls.map(([name]) => name)).toEqual(["agent.refresh"]);

  command.mockClear().mockResolvedValueOnce({ accepted: false, message: "missing" });
  expect((await refreshOwnConfiguration({ command }, pi)).accepted).toBe(false);
  expect(command).toHaveBeenCalledTimes(1);

  command
    .mockClear()
    .mockResolvedValueOnce({ accepted: true })
    .mockRejectedValueOnce(new Error("offline"));
  await expect(refreshOwnConfiguration({ command }, pi)).rejects.toThrow("offline");
  expect(command.mock.calls.map(([name]) => name)).toEqual([
    "agent.refresh",
    "agent.discoverModels",
  ]);
});

it("reports a rejected discovery and lets the picker try again", async () => {
  const command = vi
    .fn()
    .mockResolvedValueOnce({ accepted: false, code: "unavailable" })
    .mockResolvedValueOnce({ accepted: true });
  const ask = () =>
    new Promise<string>((finish) => {
      discoverForPicker({ command }, "pi", finish);
    });
  expect(await ask()).toBe("failed");
  expect(await ask()).toBe("ready");
  expect(command).toHaveBeenCalledTimes(2);
});

it("ignores a late failure from the previous picker opening", async () => {
  const previous = Promise.withResolvers<CommandOutcome>();
  const current = Promise.withResolvers<CommandOutcome>();
  const finished = Promise.withResolvers<void>();
  const finish = vi.fn(() => finished.resolve());
  const stop = discoverForPicker({ command: () => previous.promise }, "pi", finish);
  stop();
  discoverForPicker({ command: () => current.promise }, "pi", finish);
  previous.reject(new Error("offline"));
  current.resolve({ accepted: true });
  await finished.promise;
  expect(finish).toHaveBeenCalledExactlyOnceWith("ready");
});

it("discovers Antigravity chat models without a provider catalog", async () => {
  const chat = create(AgentSchema, { id: "agy-acp", agentAccounts: true });
  expect(canDiscoverModels(chat)).toBe(true);
  expect(canDiscoverModels({ ...chat, terminal: true })).toBe(false);
  expect(canDiscoverModels({ ...chat, ownOff: true })).toBe(false);
  expect(canDiscoverModels({ ...chat, newWorkDisabled: true })).toBe(false);
  const command = vi.fn().mockResolvedValue({ accepted: true });
  await refreshOwnConfiguration({ command }, chat);
  expect(command.mock.calls.map(([name]) => name)).toEqual(["agent.refresh"]);
  command.mockClear();
  discoverForPicker({ command }, chat.id, vi.fn());
  expect(command.mock.calls.map(([name]) => name)).toEqual(["agent.discoverModels"]);
});
