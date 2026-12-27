import { create } from "@bufbuild/protobuf";
import { AgentSchema, CatalogProviderSchema, ProviderKind, ProviderSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { providerPresets, providerSections } from "./providerSections.ts";

test("provider sections exclude bridges and offer only unset catalog presets", () => {
  const catalog = [
    create(CatalogProviderSchema, { id: "acme", name: "Acme" }),
    create(CatalogProviderSchema, { id: "other", name: "Other" }),
  ];
  const providers = [
    create(ProviderSchema, {
      id: "service",
      name: "Service",
      kind: ProviderKind.ENDPOINT,
      target: { target: { case: "catalog", value: { provider: "acme" } } },
    }),
    create(ProviderSchema, { id: "relay", name: "Relay", kind: ProviderKind.ENDPOINT }),
    create(ProviderSchema, { id: "bridge", name: "Bridge", kind: ProviderKind.BRIDGE }),
  ];
  expect(
    providerSections(providers, catalog).map((section) => [
      section.id,
      section.providers.map((p) => p.id),
    ]),
  ).toEqual([
    ["services", ["service"]],
    ["compatible", ["relay"]],
  ]);
  expect(
    providerPresets(providers, catalog, [create(AgentSchema, { claudeAccount: true })]).map(
      (preset) => preset.id,
    ),
  ).toEqual(["other", "endpoint", "claude"]);
});
