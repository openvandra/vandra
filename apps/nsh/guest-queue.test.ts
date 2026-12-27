import { expect, open, test } from "nsh/test";
import { COMMAND_TIMEOUT_MS } from "./src/client/timeout.ts";

const openGuest = () =>
  open("./GuestQueueProbe.tsx", { platform: "macos", width: 1000, height: 760, clock: {} });

for (const outcome of ["delayed", "checked", "late"] as const)
  test(`Guest reserves the empty editor during a ${outcome} queue restoration`, async () => {
    const app = await openGuest();
    await app.waitFor("id:message:editor");
    await app.press("label:Edit >> nth=0");
    await app.waitUntil(() => app.storage().queue === "pending");
    if (outcome !== "delayed") {
      await app.clock!.runFor(COMMAND_TIMEOUT_MS + 1);
      await app.waitUntil(() => app.storage().queue === "uncertain");
    }
    expect(app.enabled("id:message:editor")).toBe(false);
    expect(app.enabled("label:Attach files")).toBe(false);
    if (outcome === "checked") {
      await app.press("id:record");
      await app.press("Check unknown outcome");
    } else {
      await app.press("id:accept");
    }
    await app.waitUntil(() => app.storage().queue === "accepted");
    await app.type("id:message:editor", " B");
    await app.press("label:Attach files");
    await app.waitUntil(() => app.storage().picking === "true");
    await app.press("id:finish-pick");
    await app.waitUntil(() => app.enabled("id:message:submit"));
    await app.press("id:message:submit");
    await app.waitUntil(() => !!app.storage().sent);
    expect(JSON.parse(app.storage().sent)).toEqual({
      text: "A B",
      files: [
        ["a.txt", "share/a"],
        ["b.txt", "share/b"],
      ],
    });
  });

test("Guest leaves the queued message in place while a file selection is open", async () => {
  const app = await openGuest();
  await app.waitFor("id:message:editor");
  await app.press("label:Attach files");
  await app.waitUntil(() => app.storage().picking === "true");
  await app.press("label:Edit >> nth=0");
  await app.press("id:finish-pick");
  expect(app.storage().queue).toBe("idle");
  await app.type("id:message:editor", "B");
  await app.waitUntil(() => app.enabled("id:message:submit"));
  await app.press("id:message:submit");
  await app.waitUntil(() => !!app.storage().sent);
  expect(JSON.parse(app.storage().sent)).toEqual({ text: "B", files: [["b.txt", "share/b"]] });
});
