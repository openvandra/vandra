import { expect, open, test } from "nsh/test";

test("joining configuration submits edited values and a transient secret", async () => {
  const app = await open("./ViewGallery.tsx");
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-joining");
  await app.press("role:button[OpenID Connect]");
  await app.type("id:admission:/origin", "");
  await app.keyboard.press("mod+a");
  await app.type("id:admission:/origin", "https://acme.example.com");
  await app.type("id:admission:/clientSecret", "example-secret");
  await app.press("role:button[Save]");
  await app.waitUntil(() => !!app.storage()["fixture-joining"]);
  expect(JSON.parse(app.storage()["fixture-joining"])).toEqual({
    id: "oidc",
    enabled: true,
    values: {
      origin: "https://acme.example.com",
      providers: [{ name: "first" }, { name: "second" }],
    },
    secretEdited: true,
    secretPaths: ["/clientSecret"],
  });
  await app.type("id:admission:/origin", "");
  await app.keyboard.press("mod+a");
  await app.type("id:admission:/origin", "https://second.example.com");
  await app.press("role:button[Save]");
  await app.waitUntil(
    () =>
      JSON.parse(app.storage()["fixture-joining"]).values.origin === "https://second.example.com",
  );
  expect(JSON.parse(app.storage()["fixture-joining"]).secretEdited).toBe(false);
});

test("removing an admission provider reindexes edited secrets", async () => {
  const app = await open("./ViewGallery.tsx");
  await app.waitUntil(() => app.storage()["views-ready"] === "true");
  await app.press("id:gallery-joining");
  await app.press("role:button[OpenID Connect]");
  await app.type("id:admission:/providers/1/clientSecret", "example-secret");
  await app.press("role:button[Remove] >> nth=0");
  await app.press("role:button[Save]");
  await app.waitUntil(() => !!app.storage()["fixture-joining"]);
  const result = JSON.parse(app.storage()["fixture-joining"]);
  expect(result.values.providers).toEqual([{ name: "second" }]);
  expect(result.secretPaths).toEqual(["/providers/0/clientSecret"]);
});
