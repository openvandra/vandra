import { expect, open, test } from "nsh/test";

for (const running of ["no", "yes"]) {
  test(`a local photo stays visible while uploading and after switching back (running ${running})`, async () => {
    const app = await open("./LocalFirstSendProbe.tsx", {
      platform: "macos",
      width: 960,
      height: 760,
      storage: { running },
    });
    await app.waitFor("id:message:editor");
    await app.paste("id:message:editor", { files: ["bench/pixel.png"] });
    await app.wait(300);
    await app.press(running === "yes" ? "role:button[Queue]" : "role:button[Send]");
    await app.waitFor("id:pending-message:sending");
    await app.wait(200);
    expect(app.count("id:attachment-image")).toBe(1);
    await app.press("id:ctrl-s2");
    expect(app.count("id:attachment-image")).toBe(0);
    await app.press("id:ctrl-s1");
    await app.waitFor("id:attachment-image");
    await app.press("id:ctrl-fail");
    await app.waitFor("id:pending-message:failed");
    expect(app.count("id:attachment-image")).toBe(1);
    await app.press("role:button[Edit]");
    await app.press(running === "yes" ? "role:button[Queue]" : "role:button[Send]");
    await app.waitUntil(() => JSON.parse(app.storage()["send-log"] ?? "[]").length === 2);
    expect(JSON.parse(app.storage()["send-log"]!)[1].files).toEqual([67]);
  });
}
