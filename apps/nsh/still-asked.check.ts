import { expect, open, test } from "nsh/test";

test("whether a request is still asked is read once, and harmless without a Node", async () => {
  const app = await open("../StillAskedProbe.tsx", {
    network: "live",
    platform: "macos",
    width: 1100,
    height: 760,
  });
  const state = () => JSON.parse(app.storage().client ?? "{}");
  const until = (what: () => boolean) => app.waitUntil(what, { timeout: 15000 });
  const said = async (name: string) => {
    await until(() => !!app.storage()[name] || !!app.storage().failed);
    expect(app.storage().failed).toBeUndefined();
    return JSON.parse(app.storage()[name]);
  };
  await until(() => state().phase === "unpaired");
  await app.keyboard.press("mod+shift+1");
  expect(await said("away")).toEqual({ calls: 0, left: 0 });
  await app.press("id:pair");
  await until(() => state().connected && state().agents > 0);
  await app.keyboard.press("mod+shift+2");
  await until(() => state().asked === 1);
  await app.keyboard.press("mod+shift+3");
  expect(await said("waiting")).toEqual({ calls: 1, left: 0 });
  // The first answer arrived after all, and the request stays in the list.
  await app.keyboard.press("mod+shift+4");
  expect(await said("answered")).toEqual({ calls: 0, left: 0 });
}, 60000);
