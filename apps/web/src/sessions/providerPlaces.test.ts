import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  ProviderCatalogSchema,
  ProviderKind,
  ProviderSchema,
  ProviderTargetSchema,
} from "@vandra/app";
import { expect, it } from "vitest";
import { catalogPresets } from "./providerCatalog.ts";
import { ownOffLabel, providerPlaces } from "./providerPlaces.ts";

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
