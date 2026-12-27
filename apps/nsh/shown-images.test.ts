import { expect, open, test } from "nsh/test";

test("file_show, turn_show, and show_files images load, open in MediaViewer, and videos download cleanly", async () => {
  const app = await open("./ShownImagesProbe.tsx", {
    width: 900,
    height: 760,
    colorScheme: "dark",
  });
  await app.waitFor("text:Show the chart and recording.");
  await app.waitUntil(() => app.texts().includes("LOADED=3"), { timeout: 10000 });

  // All 3 tool names remain visible outside collapsed "Worked" and load their images; video renders as downloadable file.
  expect(app.texts()).toContain("LOADED=3");
  expect(app.count("role:button[chart.png]")).toBe(1);
  expect(app.count("role:button[legacy-turn.png]")).toBe(1);
  expect(app.count("role:button[legacy-files.png]")).toBe(1);
  expect(app.count("text:demo.mp4")).toBe(1);
  expect(app.count("role:button[Download demo.mp4]")).toBe(1);

  // Tapping video download triggers download handler (no error box).
  await app.press("role:button[Download demo.mp4]");
  expect(app.texts()).toContain("DOWNLOADED=demo.mp4");

  // Clicking the loaded file_show image opens MediaViewer with full-size image.
  await app.press("role:button[chart.png]");
  await app.waitUntil(() => app.texts().includes("OPENED=chart.png"), { timeout: 5000 });
  expect(app.texts()).toContain("OPENED=chart.png");
}, 60000);
