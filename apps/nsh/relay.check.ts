import { expect, open, test } from "nsh/test";

test("encrypted relay admits a synthetic identity without RTC", async () => {
  const app = await open("../Relay.tsx", { network: "live" });
  await app.waitUntil(() => app.storage().relay !== undefined, { timeout: 15000 });
  expect(app.storage().handshake).toBe("pass");
  expect(app.storage().relay).toBe("pass");
});
