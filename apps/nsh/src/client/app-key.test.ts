import { expect, test } from "nsh/test";
import { parseAppKey } from "./app-key.ts";
import { networkNameError } from "./network-name.ts";

const prefix = [
  0x30, 0x2e, 0x02, 0x01, 0, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x04, 0x22, 0x04, 0x20,
];
const fixture = {
  pkcs8: btoa(String.fromCharCode(...prefix, ...new Uint8Array(32).fill(1))),
  public: "02".repeat(32),
  network: "03".repeat(32),
  node: "04".repeat(32),
  url: "http://127.0.0.1:17879/",
  records: ["AQID"],
};

test("only the packaged desktop accepts the original local Node port", () => {
  const key = JSON.stringify({ ...fixture, url: "http://127.0.0.1:7878/" });
  expect(parseAppKey(key, true).device.url).toBe("ws://127.0.0.1:7878/ws");
  const remote = JSON.stringify({ ...fixture, url: "http://example.test:7878/" });
  expect(() => parseAppKey(remote, true)).toThrow();
});

test("app keys accept only the isolated endpoint and bounded supported identity", () => {
  const key = parseAppKey(JSON.stringify(fixture));
  expect(key.device.url).toBe("ws://127.0.0.1:17879/ws");
  expect(key.records[0]).toEqual(new Uint8Array([1, 2, 3]));
  for (const change of [
    { url: "http://127.0.0.1:7878/" },
    { url: "http://example.test:17879/" },
    { url: "http://user@127.0.0.1:17879/" },
    { pkcs8: "AQID" },
    { public: "00" },
    { records: ["x".repeat(7 * 1024 * 1024)] },
  ])
    expect(() => parseAppKey(JSON.stringify({ ...fixture, ...change }))).toThrow();
});

test("Network names use the web client's UTF-8 and control-character limits", () => {
  for (const name of ["", "a\n", "a\u0085", "\ud800", "é".repeat(33)])
    expect(typeof networkNameError(name)).toBe("string");
  for (const name of ["Synthetic Network", "é".repeat(32), "😀"])
    expect(networkNameError(name)).toBe(undefined);
});

test("app keys accept large signed-roster-sized payloads", () => {
  const records = Array(240).fill(btoa("x".repeat(512)));
  expect(parseAppKey(JSON.stringify({ ...fixture, records })).records.length).toBe(240);
});

// Parsing is not signature verification: keywire decides which records are valid.
test("identity parsing does not duplicate keywire record policy", () => {
  const records = [...Array(2049).fill("AQID"), btoa("x".repeat(1537))];
  expect(parseAppKey(JSON.stringify({ ...fixture, records })).records.length).toBe(2050);
});

import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { NativeClient } from "./client.ts";

for (const field of ["public", "network", "node"]) {
  test(`owned connection preserves a saved identity with a different ${field} key`, async () => {
    const store = memoryDeviceStore();
    const saved = parseAppKey(JSON.stringify({ ...fixture, [field]: "09".repeat(32) }));
    await store.save(saved.device, saved.records);
    let saves = 0;
    store.save = async () => {
      saves++;
      throw new Error("Unexpected write");
    };
    const client = new NativeClient(store);
    const of = KeptDevice.of;
    Object.assign(KeptDevice, { of: async () => ({}) });
    try {
      await client.connectOwned(JSON.stringify(fixture)).catch(() => {});
      expect(saves).toBe(0);
      expect(client.snapshot.phase).toBe("unpaired");
      expect(client.snapshot.error).toContain("saved");
      expect((await store.load())?.device.sealed.publicKey).toEqual(saved.device.sealed.publicKey);
    } finally {
      Object.assign(KeptDevice, { of });
      await client.close();
    }
  });
}
