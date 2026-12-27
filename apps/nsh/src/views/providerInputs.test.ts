import { BaseMode } from "@vandra/app";
import { expect, test } from "nsh/test";
import { providerInputsValid } from "./ProviderEditor.tsx";

test("provider endpoint fields and credentials are bounded before Node calls", () => {
  const manual = {
    kind: "manual" as const,
    baseUrl: "https://example.com/",
    mode: BaseMode.CHECKED,
  };
  expect(providerInputsValid("acme", "synthetic", manual)).toBe(true);
  expect(providerInputsValid("acme", "x".repeat(4097), manual)).toBe(false);
  expect(providerInputsValid("acme", "", { ...manual, baseUrl: "x".repeat(4097) })).toBe(false);
  const catalog = {
    kind: "catalog" as const,
    provider: "example",
    site: "",
    region: "",
    endpoints: {},
    variables: { region: "x".repeat(4097) },
  };
  expect(providerInputsValid("acme", "", catalog)).toBe(false);
});
