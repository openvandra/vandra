import { expect, it } from "vitest";
import { areaOf } from "./area.ts";

it("puts a page in the area its rail item lights", () => {
  expect(areaOf({ kind: "conversation", id: "a" })).toBe("projects");
  expect(areaOf({ kind: "shared", id: "09".repeat(16) })).toBe("sharing");
  // Machines, how each is reached and the relays are under Network.
  expect(areaOf({ kind: "devices", page: "lan" })).toBe("devices");
  expect(areaOf({ kind: "nodes", node: "a" })).toBe("devices");
  expect(areaOf({ kind: "relays" })).toBe("devices");
  // Not the conversations' sidebar beside the settings.
  expect(areaOf({ kind: "settings" })).toBe("settings");
});
