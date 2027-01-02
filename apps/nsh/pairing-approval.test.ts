import { expect, open, test } from "nsh/test";

test("global pairing approval modal appears on any page for another node and dispatches to that node", async () => {
  const app = await open("./PairingApprovalProbe.tsx", {
    platform: "macos",
    width: 1100,
    height: 760,
  });

  await app.waitFor("id:pairing-approval-dialog");
  await app.waitFor("482");
  await app.waitFor("910");
  await app.waitFor("A device asks to pair: Vandra NSH · server");
  await app.press("id:pairing-approval-allow");
  await app.waitUntil(() => !!app.storage().answered);
  expect(JSON.parse(app.storage().answered)).toEqual({
    nodeId: "server",
    id: "pair-android",
    allow: true,
  });
  await app.waitUntil(() => app.count("id:pairing-approval-dialog") === 0);
}, 30000);
