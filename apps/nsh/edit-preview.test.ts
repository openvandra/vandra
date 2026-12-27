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
