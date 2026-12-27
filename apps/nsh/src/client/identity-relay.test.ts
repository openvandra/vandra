import type { StoredDevice } from "@openvandra/keywire/nodekit";
import { expect, test } from "nsh/test";
import { IDENTITY_BYTES } from "./identity-limits.ts";
import { identityDeviceStore } from "./identity-store.ts";

function fixture() {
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
  return { device, identity };
}

test("explicit remote and relay identities reopen without guessing an endpoint", async () => {
  const { device, identity } = fixture();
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

test("native rosters preserve hex across chunks and reject malformed records before replacement", async () => {
  const { device, identity } = fixture();
  const bytes = new Uint8Array(16385).fill(0xab);
  bytes.set([0x01, 0x80, 0xff], 8191);
  bytes[16384] = 0x0c;
  const store = identityDeviceStore(identity);
  await store.save(device, [bytes]);
  const saved = (await identity.load())!;
  const data = JSON.parse(saved);
  expect(data.records).toEqual([`${"ab".repeat(8191)}0180ff${"ab".repeat(8190)}0c`]);
  expect((await identityDeviceStore(identity).load())?.records).toEqual([bytes]);
  await expect(store.save({ ...device, node: new Uint8Array(31) }, [])).rejects.toThrow("Invalid");
  expect(await identity.load()).toBe(saved);
  for (const record of ["a", "0g", "AF"]) {
    const invalid = JSON.stringify({ ...data, records: [record] });
    await identity.save(invalid);
    await expect(identityDeviceStore(identity).load()).rejects.toThrow("Invalid");
    await expect(identityDeviceStore(identity).saveRecords([])).rejects.toThrow("Invalid");
    expect(await identity.load()).toBe(invalid);
  }
});

test("the native identity limit includes UTF-8 metadata and roster separators", async () => {
  const { device, identity } = fixture();
  const store = identityDeviceStore(identity);
  const empty = new Uint8Array(0);
  await store.save({ ...device, url: "wss://node.example.test/café/résumé" }, [empty, empty]);
  const saved = (await identity.load())!;
  const remaining = IDENTITY_BYTES - new TextEncoder().encode(saved).length;
  const tooLarge = new Uint8Array(Math.floor(remaining / 2) + 1);
  await expect(store.saveRecords([empty, tooLarge])).rejects.toThrow("exceeds limit");
  expect(await identity.load()).toBe(saved);
});
