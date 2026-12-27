import { expect, open, test } from "nsh/test";

const uri =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4";
test("launch and running URL delivery open only the matching synthetic session", async () => {
  const session = "28292a2b2c2d2e2f3031323334353637";
  const cold = await open("../LinkProbe.tsx", { platform: "ios", urlScheme: uri });
  expect(cold.storage()["opened-session"]).toBe(session);
  const warm = await open("../LinkProbe.tsx", { platform: "ios" });
  await warm.openWithUrl(
    uri.replace("/nodes/fausukzmfuxc6mbrgiztinjwg4/", "/nodes/aaaaaaaaaaaaaaaaaaaaaaaaaa/"),
  );
  expect(warm.storage()["opened-session"]).toBeUndefined();
  await warm.openWithUrl(uri);
  expect(warm.storage()["opened-session"]).toBe(session);
  const twin = await open("../LinkProbe.tsx", { platform: "ios" });
  await twin.openWithUrl(`https://node.example.test/#/${uri.slice("vandra://".length)}`);
  expect(twin.storage()["opened-session"]).toBe(session);
});
