import { expect, open, test } from "nsh/test";

test("a pairing is forgotten only once confirmed", async () => {
  const app = await open("./NetworksProbe.tsx", { platform: "macos", width: 1100, height: 760 });
  await app.press("role:button[Settings]");
  await app.press("id:forget-network");
  await app.press("role:button[Cancel]");
  await app.waitFor("id:forget-network-confirm", { state: "gone" });
  expect(app.count("id:pair-link")).toBe(0);
  await app.press("id:forget-network");
  await app.press("id:forget-network-confirm");
  await app.waitFor("id:pair-link");
});

test("the next pairing starts at home, not where the last one was forgotten", async () => {
  const app = await open("./NetworksProbe.tsx", { platform: "macos", width: 1100, height: 760 });
  await app.press("role:button[Settings]");
  await app.press("id:forget-network");
  await app.press("id:forget-network-confirm");
  await app.type("id:pair-link", "synthetic");
  await app.press("id:pair");
  await app.waitFor("id:pair-link", { state: "gone" });
  expect(app.count("id:forget-network")).toBe(0);
  await expect(app.press("role:button[Back]")).rejects.toThrow("is disabled");
});
