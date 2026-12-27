import { expect, open, test } from "nsh/test";

test("another relay can be added after three saved relays", async () => {
  const app = await open("./ViewGallery.tsx");
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-relays");
  await app.type("id:relay-url", "wss://four.example.com/");
  await app.press("id:relay-add");
  await app.waitUntil(() => app.storage()["fixture-relays"] === "4");
});

test("preferring a relay passes its new order to the caller", async () => {
  const app = await open("./ViewGallery.tsx");
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-relays");
  await app.press("role:button[Prefer wss://two.example.com/]");
  await app.waitUntil(() => !!app.storage()["fixture-relay-order"]);
  expect(JSON.parse(app.storage()["fixture-relay-order"])).toEqual([
    "wss://two.example.com/",
    "wss://one.example.com/",
    "wss://three.example.com/",
  ]);
});
