import { open, test } from "nsh/test";

test("network sidebar and All machines list every machine and switch to the chosen one", async () => {
  const app = await open("./DraftPlaceProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });

  await app.waitFor("role:button[Network]");
  await app.press("role:button[Network]");
  await app.waitFor("role:button[All machines]");
  await app.waitFor("role:button[laptop]");
  await app.waitFor("role:button[server]");
  await app.waitFor("role:button[away]");

  // All machines page lists all roster machines and switches to the clicked machine.
  await app.press("role:button[All machines]");
  await app.waitUntil(() => app.count("role:button[server]") >= 2);
  await app.waitUntil(() => app.count("role:button[away]") >= 2);
  await app.press("role:button[server] >> nth=1");
  await app.waitUntil(() => app.storage().switched === "server");
  await app.waitFor("role:button[api]");

  // Switching back from the Network sidebar updates the active machine.
  await app.press("role:button[laptop]");
  await app.waitUntil(() => app.storage().switched === "laptop");
  await app.waitFor("role:button[app]");

  // Selecting another machine on Devices & relays (NetworkPage) also switches to it.
  await app.press("role:button[Devices & relays]");
  await app.waitFor("id:network-machine >> nth=1");
  await app.press("id:network-machine >> nth=1");
  await app.waitUntil(() => app.storage().switched === "server");
  await app.waitFor("role:button[api]");
}, 30000);
