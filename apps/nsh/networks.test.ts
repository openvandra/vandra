import { expect, open, test } from "nsh/test";

test("changing Network closes the previous client and reopening restores the selected slot", async () => {
  const app = await open("./NetworksProbe.tsx", { platform: "ios" });
  await app.waitUntil(() => app.storage()["active-account"] === "primary");
  await app.press("label:Toggle Sidebar");
  await app.press("role:button[Settings]");
  await app.waitUntil(() => !app.shows("Search"));
  await app.press("role:button[Add Network]");
  await app.waitUntil(() => app.storage()["active-account"] !== "primary");
  const second = app.storage()["active-account"];
  expect(app.storage()["closed-account"]).toBe("primary");
  expect(JSON.parse(app.storage()["native-networks"]).selected).toBe(second);
  await app.press("label:Toggle Sidebar");
  await app.press("role:button[Settings]");
  await app.waitUntil(() => !app.shows("Search"));
  await app.press("id:saved-networks");
  await app.press("role:option[Network]");
  await app.waitUntil(() => app.storage()["active-account"] === "primary");
  expect(app.storage()["closed-account"]).toBe(second);
  const reopened = await open("./NetworksProbe.tsx", { platform: "ios", storage: app.storage() });
  await reopened.waitUntil(() => reopened.storage()["active-account"] === "primary");
  expect(JSON.parse(reopened.storage()["native-networks"]).networks.length).toBe(2);
});

test("Anonymous shares opens from Settings on the active Network", async () => {
  const app = await open("./NetworksProbe.tsx", {
    platform: "macos",
    colorScheme: "dark",
    width: 1100,
    height: 760,
  });
  await app.waitUntil(() => app.storage()["active-account"] === "primary");
  await app.press("role:button[Settings]");
  await app.press("role:button[Anonymous shares]");
  await app.waitFor("id:anonymous-link");
  expect(app.texts()).toContain("Shared conversations");
  expect(app.storage()["active-account"]).toBe("primary");
});
