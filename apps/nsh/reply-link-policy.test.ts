import { expect, open, test } from "nsh/test";

const places = ["Heading", "Body", "List", "Table", "Note"];

test("session chips report exactly one visit from each Markdown position", async () => {
  const app = await open("./ReplyLinkProbe.tsx", { platform: "macos", width: 1000, height: 940 });
  let visits = 0;
  for (const place of places) {
    await app.press(`text:Chat${place}`);
    expect(app.storage()["reply-visit"]).toBe(`${++visits}/fausukzmfuxc6mbrgiztinjwg4`);
  }
});

test("invitations and their HTTPS pairing twins are inert text throughout a reply", async () => {
  const app = await open("./ReplyLinkProbe.tsx", { platform: "macos", width: 1000, height: 940 });
  await app.waitFor("ChatNote");
  const pressable: string[] = [];
  for (const place of places) {
    for (const label of [`Join${place}`, `Pair${place}`]) {
      expect(app.texts().join(" ")).toContain(label);
      try {
        await app.press(`text:/${label}/`);
        pressable.push(label);
      } catch (error) {
        expect(String(error)).toContain("no pressable view");
      }
    }
  }
  expect(pressable).toEqual([]);
  expect(app.storage()["reply-visit"]).toBeUndefined();
});
