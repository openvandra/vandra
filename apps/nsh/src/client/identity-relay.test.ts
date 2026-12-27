import type { StoredDevice } from "@openvandra/keywire/nodekit";
import { expect, test } from "nsh/test";
import { identityDeviceStore } from "./identity-store.ts";

test("explicit remote and relay identities reopen without guessing an endpoint", async () => {
  let value: string | null = null;
  const identity = {
    load: async () => value,
    save: async (next: string) => {
      value = next;
    },
    delete: async () => {
      value = null;
    },
  };
  const device: StoredDevice = {
    sealed: { kind: "raw-v1", privateKey: new Uint8Array(32), publicKey: new Uint8Array(32) },
    network: new Uint8Array(32),
    node: new Uint8Array(32),
    url: "",
  };
  for (const url of ["", "wss://node.example.test/ws"]) {
    await identityDeviceStore(identity).save({ ...device, url }, [new Uint8Array([1])]);
    const reopened = await identityDeviceStore(identity).load();
    expect(reopened?.device.url).toBe(url);
    expect(reopened?.records[0][0]).toBe(1);
  }
  for (const url of ["file:///tmp/node", "ws://name:password@node.example.test/ws"]) {
    let rejected = false;
    try {
      await identityDeviceStore(identity).save({ ...device, url }, []);
    } catch {
      rejected = true;
    }
    expect(rejected).toBe(true);
  }
  await identityDeviceStore(identity).clear();
  expect(await identityDeviceStore(identity).load()).toBe(undefined);
});
