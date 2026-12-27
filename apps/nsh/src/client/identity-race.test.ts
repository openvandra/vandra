import { create } from "@bufbuild/protobuf";
import { KeptDevice } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { SharedSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { fileIdentityStore } from "../identity.ts";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { parseAppKey } from "./app-key.ts";
import { NativeClient } from "./client.ts";
import { identityDeviceStore } from "./identity-store.ts";
import { generateIdentity } from "./pair.ts";

const prefix = [48, 46, 2, 1, 0, 48, 5, 6, 3, 43, 101, 110, 4, 34, 4, 32];
const appKey = JSON.stringify({
  pkcs8: btoa(String.fromCharCode(...prefix, ...new Uint8Array(32).fill(7))),
  public: "08".repeat(32),
  network: "09".repeat(32),
  node: "0a".repeat(32),
  url: "http://127.0.0.1:17979/",
  records: ["AQID"],
});

function sharedFiles() {
  const suffix = crypto.getRandomValues(new Uint32Array(4)).join("-");
  const open = () => fileIdentityStore("test-race", `identity-${suffix}`);
  return {
    first: identityDeviceStore(open()),
    second: identityDeviceStore(open()),
    cleanup: () => open().delete(),
  };
}

test("forget refuses a roster admitted after the last empty-roster check", async () => {
  const { first, second, cleanup } = sharedFiles();
  const { device, records } = parseAppKey(appKey);
  const client = new NativeClient({
    ...first,
    async clear() {
      await second.saveRecords(records);
      await first.clear();
    },
  });
  try {
    await first.save(device, []);
    await client.restore();
    expect(client.snapshot.pendingPairing).toBe(true);
    const forgotten = await client.forgetPendingPairing(client.snapshot.pairingVersion);
    expect((await second.load())?.records).toEqual(records);
    expect(forgotten).toBe(false);
    expect(client.snapshot.error.length > 0).toBe(true);
  } finally {
    await client.close();
    await cleanup();
  }
});

test("a late helper save cannot overwrite another instance's new identity", async () => {
  const { first, second, cleanup } = sharedFiles();
  const { device } = parseAppKey(appKey);
  const other = { ...device, sealed: await generateIdentity() };
  const client = new NativeClient({
    ...first,
    async save(next, records) {
      await first.save(next, records);
      throw new Error("Unexpected overwrite");
    },
  });
  const verify = KeptDevice.of;
  KeptDevice.of = async () => {
    await second.save(other, []);
    return {} as KeptDevice;
  };
  try {
    await client.connectOwned(appKey).catch(() => {});
    const saved = await second.load();
    expect(saved?.device.sealed.publicKey).toEqual(other.sealed.publicKey);
    expect(saved?.records).toEqual([]);
    expect(client.snapshot.phase).toBe("unpaired");
  } finally {
    KeptDevice.of = verify;
    await client.close();
    await cleanup();
  }
});

for (const operation of ["forget", "saveRecords"]) {
  test(`opening a share cannot retarget the original device's ${operation}`, async () => {
    const suffix = crypto.getRandomValues(new Uint32Array(4)).join("-");
    const open = () => fileIdentityStore("test-share", `identity-${suffix}`);
    const primary = identityDeviceStore(open());
    const replacement = identityDeviceStore(open());
    const client = new NativeClient(primary);
    const { device, records } = parseAppKey(appKey);
    const openState = State.open;
    const openDevice = KeptDevice.open;
    try {
      await primary.save(device, records);
      const network = new SyntheticNetwork([{ sessions: 1, projects: 1, running: 0 }]);
      network.install(State, KeptDevice);
      await client.restore();
      expect(client.snapshot.phase).toBe("paired");
      KeptDevice.open = openDevice;
      await replacement.load();
      await replacement.clear();
      await replacement.save({ ...device, sealed: await generateIdentity() }, []);
      const before = await open().load();
      const share = create(SharedSchema, { id: new Uint8Array(32) });
      const guest = await client.guest(share).catch(() => undefined);
      const late = operation === "forget" ? client.forget() : primary.saveRecords(records);
      const refused = await late.then(
        () => false,
        () => true,
      );
      expect((await open().load()) === before).toBe(true);
      expect(refused).toBe(true);
      expect(guest !== undefined).toBe(true);
    } finally {
      KeptDevice.open = openDevice;
      State.open = openState;
      await client.close();
      await open().delete();
    }
  });
}
