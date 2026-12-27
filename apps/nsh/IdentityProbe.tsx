import { openKeypair } from "@openvandra/keywire";
import type { StoredDevice } from "@openvandra/keywire/nodekit";
import { mount, Storage, Text } from "nsh";
import { IdentityFile, IdentityKeychain } from "vandra-keychain";
import { keychainDeviceStore } from "./src/client/keychain-store.ts";
import { generateIdentity } from "./src/client/pair.ts";

const account = `test-${Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("")}`;
const check = (condition: unknown) => {
  if (!condition) throw new Error("Identity check failed");
};
const rejects = async (fn: () => Promise<unknown>) => {
  let rejected = false;
  try {
    await fn();
  } catch {
    rejected = true;
  }
  check(rejected);
};
async function run() {
  // The keychain may ask the user: this probe runs only when asked to.
  if ((await IdentityFile.backend()) !== "keychain")
    throw new Error("Set VANDRA_NATIVE_IDENTITY_STORE=keychain to run the keychain probe");
  const store = keychainDeviceStore(account);
  try {
    check((await store.load()) === undefined);
    const device: StoredDevice = {
      sealed: await generateIdentity(),
      network: new Uint8Array(32).fill(1),
      node: new Uint8Array(32).fill(2),
      url: "ws://127.0.0.1:17879/ws",
    };
    await store.save(device, [new Uint8Array([3])]);
    const reopened = keychainDeviceStore(account);
    const kept = await reopened.load();
    check(kept);
    const keypair = await openKeypair(kept!.device.sealed);
    check(keypair.publicKey.every((byte, i) => byte === device.sealed.publicKey[i]));
    await reopened.saveRecords([new Uint8Array([4])]);
    check((await store.load())!.records[0][0] === 4);
    // Exercise the whole keywire-sized storage envelope, independently of signature checks.
    await store.save(
      device,
      Array.from({ length: 2048 }, () => new Uint8Array(1536)),
    );
    check((await store.load())!.records.length === 2048);
    await store.saveRecords([new Uint8Array([4])]);
    await rejects(() => store.save(device, [new Uint8Array(4 * 1024 * 1024)]));
    check((await reopened.load())!.records[0][0] === 4);
    const tampered = (await store.load())!.device.sealed;
    if (tampered.kind !== "raw-v1") throw new Error("Expected native identity");
    tampered.publicKey[0] ^= 1;
    await rejects(() => openKeypair(tampered));
    await IdentityKeychain.write(account, "invalid synthetic record");
    await rejects(() => store.load());
    await rejects(() => IdentityKeychain.read("outside-native-namespace"));
    await store.clear();
    check((await IdentityKeychain.read(account)) === null);
    await Storage.setItem("identity-result", "pass");
  } catch (error) {
    await Storage.setItem("identity-result", String(error));
  } finally {
    try {
      await store.clear();
      await Storage.setItem(
        "identity-cleaned",
        String((await IdentityKeychain.read(account)) === null),
      );
    } catch (error) {
      await Storage.setItem("identity-cleaned", String(error));
    }
  }
}
mount(() => {
  void run();
  return <Text>Checking synthetic native identity</Text>;
});
