import { expect, open, test } from "nsh/test";

test("conversation fixture opens at phone and desktop widths", async () => {
  for (const width of [390, 960]) {
    const app = await open("./ViewGallery.tsx", { platform: "macos", width, height: 760 });
    await app.waitUntil(() => app.storage()["views-ready"] === "true");
    await app.press("id:appearance");
    await app.press("id:gallery-providers");
    await app.press("Example");
    await app.waitUntil(() => app.storage()["fixture-provider-selected"] === "example");
    await app.press("id:gallery-provider-models");
    await app.press("Fetch");
    await app.waitUntil(() => app.storage()["fixture-provider-fetch"] === "true");
    await app.press("id:gallery-provider-editor");
    await app.type("id:provider-name", " ");
    await app.keyboard.press("mod+a");
    await app.paste("id:provider-name", { text: "Example" });
    await app.type("id:provider-url", "https://example.com/v1");
    await app.type("id:provider-secret", "synthetic-key");
    await app.press("id:provider-save");
    await app.waitUntil(() => app.storage()["fixture-provider-save"] === "Example");
    await app.press("id:gallery-provider-uncertain");
    await app.press("role:button[Check again]");
    await app.waitUntil(() => app.storage()["fixture-provider-check"] === "example-uncertain");
    await app.press("id:gallery-sharing");
    await app.press("id:sharing-reviews");
    await app.press("Allow");
    await app.waitUntil(() => app.storage()["fixture-review"] === "linux-box:sample-review:true");
    await app.press("id:gallery-pair-device");
    await app.press("Allow");
    await app.waitUntil(() => app.storage()["fixture-pair-answer"] === "example-pair:true");
    await app.press("id:gallery-network-name");
    await app.type("id:network-name", " example");
    await app.press("Save");
    await app.waitUntil(() => app.storage()["fixture-network-name"] === "acme example");
    await app.press("id:gallery-lan");
    await app.press("id:lan-enabled");
    await app.waitUntil(() => app.storage()["fixture-lan"] === "false");
    await app.press("id:gallery-https");
    await app.press("id:https-save");
    await app.waitUntil(() => app.storage()["fixture-https"] === ":7443");
    await app.press("id:gallery-password");
    await app.type("id:network-password", "synthetic-password");
    await app.press("id:password-save");
    await app.waitUntil(() => app.storage()["fixture-password"] === "saved");
    await app.press("id:gallery-relays");
    await app.type("id:relay-url", "wss://relay.example.com/");
    await app.press("id:relay-add");
    await app.waitUntil(() => app.storage()["fixture-relays"] === "4");
    await app.press("id:gallery-add-machine");
    await app.press("Download for Mac");
    await app.waitUntil(() => !!app.storage()["fixture-machine-download"]);
    await app.press("id:gallery-own-config");
    await app.press("role:switch[Sample agent]");
    await app.waitUntil(() => app.storage()["fixture-own-change"] === "sample:true");
    await app.press("id:gallery-bridge");
    await app.press("id:bridge-source");
    await app.press("linux-box · Sample agent");
    await app.waitUntil(() => app.storage()["fixture-bridge"] === "node-example");
    await app.press("id:gallery-usage");
    await app.press("id:gallery-settings");
    await app.press("id:settings-dark");
    await app.waitUntil(() => app.storage()["fixture-theme"] === "dark");
    await app.press("id:gallery-rows");
    await app.press("id:gallery-machine");
    await app.press("id:gallery-network");
    await app.press("id:gallery-shown");
    await app.press("role:button[Download report.txt]");
    await app.waitUntil(() => !!app.storage()["fixture-download"]);
    expect(app.storage()["fixture-download"]).toBe("image/example/file");
    await app.press("id:gallery-media");
    await app.press("role:button[Download picture.png]");
    await app.waitUntil(() => !!app.storage()["fixture-attachment-download"]);
    expect(JSON.parse(app.storage()["fixture-attachment-download"])).toEqual({
      blob: "image/example/picture",
      name: "picture.png",
      mediaType: "image/png",
      size: 64,
    });
    await app.press("id:gallery-questions");
    await app.press("id:question-format-Summary");
    await app.press("role:button[Send answers]");
    await app.waitUntil(() => !!app.storage()["fixture-answers"]);
    expect(JSON.parse(app.storage()["fixture-answers"])).toEqual([
      { questionId: "format", choices: ["Summary"], text: "" },
    ]);
    await app.press("id:gallery-new");
    await app.type("id:message:editor", "Summarize the project");
    await app.press("id:message:submit");
    await app.waitUntil(() => !!app.storage()["fixture-submission"]);
    expect(app.storage()["fixture-submission"].includes("Summarize the project")).toBe(true);
  }
});
