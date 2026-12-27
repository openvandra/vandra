import { expect, open, test } from "nsh/test";

const typed = "synthetic-value";
const probe = () => open("./SecretProbe.tsx", { width: 1000, height: 800 });

test("a secret is given once, hidden until shown, and gone from the card after", async () => {
  const app = await probe();
  await app.type("id:secret-token", typed);
  expect(app.texts().some((text) => text.includes(typed))).toBe(false);
  await app.press("id:secret-save");
  await app.waitUntil(() => !!app.storage()["given-first"]);
  expect(app.storage()["given-first"]).toBe(JSON.stringify({ token: typed }));
  await app.press("id:again");
  await expect(app.press("id:secret-save")).rejects.toThrow("is disabled");
  await app.type("id:secret-token", "other");
  await app.press("id:secret-save");
  await app.waitUntil(() => !app.storage()["given-first"].includes(typed));
  expect(app.storage()["given-first"]).toBe(JSON.stringify({ token: "other" }));
});

test("what was typed for one request does not reach the next", async () => {
  const app = await probe();
  await app.type("id:secret-token", typed);
  await app.press("id:next");
  await app.waitFor("id:secret-token");
  await expect(app.press("id:secret-save")).rejects.toThrow("is disabled");
  await app.press("id:secret-decline");
  await app.waitUntil(() => !!app.storage()["given-second"]);
  expect(app.storage()["given-second"]).toBe("null");
  expect(app.storage()["given-first"]).toBe(undefined);
});

test("a secret whose outcome was lost can be given again once the Node still asks", async () => {
  const app = await open("./SecretRetryProbe.tsx", { width: 1000, height: 800 });
  await app.type("id:secret-token", typed);
  await app.press("id:secret-save");
  await app.waitUntil(() => !!app.storage().reading);
  await expect(app.press("id:secret-decline")).rejects.toThrow("is disabled");
  await app.press("id:read");
  await expect(app.press("id:secret-save")).rejects.toThrow("is disabled");
  await app.type("id:secret-token", "again");
  await app.press("id:secret-save");
  await app.waitUntil(() => app.storage().sent === JSON.stringify({ token: "again" }));
});
