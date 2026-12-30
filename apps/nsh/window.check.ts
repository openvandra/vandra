import { expect, open, test } from "nsh/test";
import fixture from "./node.json";

test("a closed window is only hidden, and the Dock shows it again", async () => {
  // The identity is kept here, not in the home of whoever runs this.
  let claimed = false;
  let identity: string | null = null;
  const app = await open("../App.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
    modules: {
      "vandra-keychain": {
        "IdentityFile.backend": () => "",
        "IdentityFile.read": () => identity,
        "IdentityFile.write": (_account: string, value: string) => {
          identity = value;
        },
        "IdentityFile.remove": () => {
          identity = null;
        },
        "ManagedNode.claim": () => {
          claimed = true;
          return true;
        },
        "ManagedNode.exists": () => false,
        "ManagedNode.stop": () => null,
      },
      "vandra-mobile": { "LanDiscovery.scan": () => "[]" },
    },
  });
  await app.waitFor("id:pair-link");
  expect(claimed).toBe(true);
  await app.type("id:pair-link", fixture.invite);
  await app.press("id:pair");
  await app.waitFor("role:button[New conversation] >> nth=0", { timeout: 15000 });
  const paired = identity;
  expect(paired).not.toBe(null);

  for (let time = 0; time < 2; time++) {
    await app.window("main").pressClose();
    // Closed for good, it would take down the client, which is what notifies.
    expect(app.window("main").state()?.visible).toBe(false);
    await app.reopen();
    expect(app.window("main").state()?.visible).toBe(true);
    await app.waitFor("role:button[New conversation] >> nth=0", { timeout: 15000 });
    expect(identity).toBe(paired);
  }
}, 60000);
