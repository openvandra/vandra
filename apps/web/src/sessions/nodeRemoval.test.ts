import { create } from "@bufbuild/protobuf";
import { DeviceSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { networkGraph } from "./network.ts";

describe("networkGraph orphaned desktop app", () => {
  it("exposes an unattached app device in the device list so it can be revoked", () => {
    const attached = create(DeviceSchema, {
      key: "app-live",
      name: "Vandra app",
      app: true,
      nodeKey: "m1",
    });
    const orphaned = create(DeviceSchema, {
      key: "app-gone",
      name: "Vandra app",
      app: true,
      nodeKey: "",
    });
    const graph = networkGraph({
      machines: [{ key: "m1", name: "Live", os: "darwin", reached: true }],
      devices: [attached, orphaned],
      relays: [],
      connections: new Map(),
      own: "browser-1",
    });
    expect(graph.devices.map((d) => d.device.key)).toEqual(["app-gone"]);
  });
});
