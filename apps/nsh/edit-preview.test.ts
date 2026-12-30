import { expect, open, test } from "nsh/test";

const capture = false;
const start = (mode: string, scheme: string) =>
  open("./EditPreviewProbe.tsx", {
    width: 790,
    height: 680,
    platform: "macos",
    storage: { mode, scheme },
  });
type Page = Awaited<ReturnType<typeof start>>;
async function shot(app: Page, name: string) {
  await app.wait(400);
  console.log(name, JSON.stringify(app.texts().slice(0, 25)).slice(0, 430));
  if (capture) await app.screenshot(".nsh/edit-" + name + ".png");
}
function unpaged(app: Page) {
  for (const action of ["Previous", "Next"])
    expect(app.count("role:button[" + action + "]")).toBe(0);
}
for (const scheme of ["dark", "light"]) {
  for (const [mode, count] of [
    ["short", 32],
    ["diff", 6000],
    ["add", 600],
    ["remove", 600],
  ] as const) {
    test("five styled rows precede the continuous " + mode + " change in " + scheme, async () => {
      const app = await start(mode, scheme);
      await app.waitFor("id:review");
      await app.press("id:review");
      await shot(app, mode + "-" + scheme);
      unpaged(app);
      const more = "Show all " + count + " lines";
      expect(app.texts().includes(more)).toBe(true);
      expect(app.texts().filter((s) => s.startsWith("const mile")).length).toBe(5);
      expect(app.texts().includes(mode === "add" || mode === "remove" ? "1" : "21")).toBe(true);
      if (mode !== "remove") expect(app.texts().includes("+")).toBe(true);
      if (mode !== "add") expect(app.texts().includes("−")).toBe(true);
      await app.press("text:" + more);
      await shot(app, mode + "-open-" + scheme);
      unpaged(app);
      if (mode === "diff") {
        expect(app.texts().length).toBeLessThan(800);
        // The native driver emits 20 points of motion per display frame.
        // Cross several viewports, then check the end on a shorter virtual list.
        await app.scroll("id:turn-diff:review:lines", 1600);
        await app.waitUntil(
          () =>
            app
              .texts()
              .some(
                (s) =>
                  /^const mile(\d+) =/.test(s) && Number(s.match(/^const mile(\d+)/)?.[1]) > 70,
              ),
          { timeout: 6000 },
        );
        expect(app.texts().length).toBeLessThan(800);
        await shot(app, "middle-" + scheme);
      } else {
        expect(app.texts().includes("const mile6 = 6;")).toBe(true);
        if (mode === "add") {
          await app.scroll("id:turn-diff:review:lines", 12500);
          await app.waitUntil(() => app.texts().includes("const mile600 = 600;"), {
            timeout: 6000,
          });
          await shot(app, "end-" + scheme);
        }
      }
    });
  }
  for (const mode of ["letter", "summary"]) {
    test(mode + " keeps Markdown throughout in " + scheme, async () => {
      const app = await start(mode, scheme);
      await app.wait(400);
      if (mode === "summary") await app.press("Show summary");
      else if (app.count("text:Show all")) await app.press("text:Show all");
      await shot(app, mode + "-" + scheme);
      unpaged(app);
      for (const word of ["Field notes", "Grove", "Bring water", "Trail end"])
        expect(app.texts().includes(word)).toBe(true);
    });
  }
}
