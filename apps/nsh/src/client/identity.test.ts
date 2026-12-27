import { expect, open, test } from "nsh/test";
import { IdentityFile } from "vandra-keychain";

// This writes to and deletes from the machine's real keychain, which may ask its user:
// it runs only where VANDRA_NATIVE_IDENTITY_STORE=keychain says so. Skipped is not checked.
const keychain = (await IdentityFile.backend()) === "keychain" ? test : test.skip;

keychain(
  "Keychain keeps the identity across stores and rejects corrupt or oversized records",
  async () => {
    const app = await open("../../IdentityProbe.tsx");
    await app.waitUntil(() => !!app.storage()["identity-cleaned"], { timeout: 15000 });
    expect(app.storage()).toEqual({ "identity-result": "pass", "identity-cleaned": "true" });
  },
);
