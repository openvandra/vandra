import { expect, test } from "nsh/test";
import { validateNetworkName } from "./networkName.ts";

test("network names reject empty, overlong, controls and unpaired surrogates", () => {
  expect(validateNetworkName("acme")).toBeUndefined();
  expect(validateNetworkName("")).toBe("network.nameRequired");
  expect(validateNetworkName("é".repeat(33))).toBe("network.nameLong");
  expect(validateNetworkName("acme\u0001")).toBe("network.nameInvalid");
  expect(validateNetworkName("\ud800")).toBe("network.nameInvalid");
});
