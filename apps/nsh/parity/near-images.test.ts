import { expect, open, test } from "nsh/test";

const capture = false;

test("long-turn images load only near the viewport and large images stay explicit", async () => {
  const app = await open("./NearImagesProbe.tsx", { platform: "macos", width: 800, height: 600 });
  const loaded = (id: string) => JSON.parse(app.storage().states || "{}")[id]?.status === "loaded";
  const reads = () => JSON.parse(app.storage().reads || "[]");
  await app.waitUntil(() => loaded("first"));
  expect(reads()).toEqual(["first"]);
  if (capture) await app.screenshot(".nsh/parity/near-images-top.png");
  await app.scroll("id:long-turn", 2600);
  await app.waitUntil(() => loaded("far"));
  expect(reads()).toEqual(["first", "far"]);
  if (capture) await app.screenshot(".nsh/parity/near-images-bottom.png");
  await app.scroll("id:long-turn", -2600);
  await app.wait(200);
  expect(reads()).toEqual(["first", "far"]);
}, 30000);
