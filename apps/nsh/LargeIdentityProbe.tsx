import "./src/runtime/message-channel.ts";
import { KeptDevice } from "@openvandra/keywire/nodekit";
import { mount, Storage, Text } from "nsh";
import { IdentityFile } from "vandra-keychain";
import fixture from "./.nsh/large-identity.json";
import { identityDeviceStore } from "./src/client/identity-store.ts";
import { keychainIdentityStore } from "./src/client/keychain-store.ts";
import { pairIdentity } from "./src/client/pair.ts";
import { fileIdentityStore } from "./src/identity.ts";

const bytes = (s: string) => Uint8Array.from(s.match(/../g)!, (b) => Number.parseInt(b, 16));
const target = {
  url: fixture.url,
  network: bytes(fixture.network),
  node: bytes(fixture.publicKey),
};
const check = (condition: unknown, stage = "unspecified") => {
  if (!condition) throw new Error(`Large roster check failed: ${stage}`);
};
async function run() {
  let admitted = 0;
  // The keychain may ask the user: it is tested only when asked for.
  const keychain = (await IdentityFile.backend()) === "keychain";
  for (const backend of keychain
    ? [fileIdentityStore, keychainIdentityStore]
    : [fileIdentityStore]) {
    const account = `test-${crypto.randomUUID()}`;
    const identity = backend(account);
    const store = identityDeviceStore(identity);
    try {
      // Refuse the post-admission save once, while keeping the pre-admission key.
      let fail = true;
      const failing = {
        ...store,
        save: async (...args: Parameters<typeof store.save>) => {
          if (fail && args[1].length) {
            fail = false;
            throw new Error("Synthetic disk failure");
          }
          await store.save(...args);
        },
      };
      let error = "";
      try {
        await pairIdentity(target, { app: "vandra", name: "Synthetic native", store: failing });
      } catch (cause) {
        error = String(cause);
      }
      check(error.includes("Node admitted this device"), `post-admission failure: ${error}`);
      const pending = await store.load();
      check(pending && !pending.records.length, "pending identity");
      const paired = await pairIdentity(target, {
        app: "vandra",
        name: "Synthetic native",
        store: identityDeviceStore(backend(account)),
      });
      check(paired.keypair.publicKey.every((b, i) => b === pending!.device.sealed.publicKey[i]));
      const reloaded = await KeptDevice.open(identityDeviceStore(backend(account)));
      check(reloaded?.standing() === "ok", "reloaded standing");
      const records = (await store.load())!.records;
      check(records.length > 220 && records.reduce((n, r) => n + r.length, 0) > 65536);
      admitted++;
      check(
        reloaded!.roster.members(Date.now()).filter((m) => m.name === "Synthetic native").length ===
          admitted,
        "retry did not add a second device",
      );
    } finally {
      await store.clear();
    }
  }
  await Storage.setItem("large-identity", "pass");
}
mount(() => {
  void run().catch((e) => Storage.setItem("large-identity", String(e)));
  return <Text>Synthetic roster persistence</Text>;
});
