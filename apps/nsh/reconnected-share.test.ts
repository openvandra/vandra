import { decodeShareLink } from "@vandra/app";
import { expect, open, test } from "nsh/test";

test("an open share dialog recovers the original link after a same-Node reconnect", async () => {
  const app = await open("./ReconnectedShareProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 900,
  });
  await app.press("role:button[Create link]");
  await app.waitUntil(() => app.storage().settled === "yes");
  expect(app.storage().calls).toBe("1");
  await app.press("role:button[Check again]");
  await app.press("role:dialog >> label:Copy");
  const link = app.clipboard()!;
  expect(link).toContain("https://a.example/#/share/");
  expect([...decodeShareLink(link.split("#/share/")[1]!).invite]).toEqual([1]);
  expect(app.storage().calls).toBe("1");
});
