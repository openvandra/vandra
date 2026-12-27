import { expect, open, test } from "nsh/test";

test("Exit and lending controls submit their selected data", async () => {
  const app = await open("./ExitProbe.tsx");
  await app.type("id:exit-code", "vandra-exit:example");
  await app.type("id:exit-addresses", "linux-box:7879, example.com:443");
  await app.press("id:exit-add");
  await app.waitUntil(() => !!app.storage().exit);
  expect(JSON.parse(app.storage().exit!)).toEqual({
    code: "vandra-exit:example",
    addresses: ["linux-box:7879", "example.com:443"],
  });
  await app.press("id:lending-open");
  await app.type("id:lending-label", "sam");
  await app.press("id:lending-entry:sample/");
  await app.press("id:lending-create");
  await app.waitUntil(() => !!app.storage().lending);
  expect(JSON.parse(app.storage().lending!)).toEqual({
    entries: [{ agent: "sample", provider: "" }],
    label: "sam",
  });
});
