import { open, test } from "nsh/test";

test("sidebar presses route to each selected session", async () => {
  const app = await open("./DraftProbe.tsx", {
    platform: "macos",
    width: 1000,
    height: 800,
  });
  for (const id of ["first", "second", "first"]) {
    await app.press(`id:sidebar-row:${id} >> role:button >> nth=0`);
    await app.waitUntil(() => app.storage()["opened-session"] === id);
  }
});
