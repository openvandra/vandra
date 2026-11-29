import { describe, expect, it } from "vitest";
import { webPage } from "./preview.tsx";

describe("webPage", () => {
  const app = "https://vandra.example/#/c/1";
  it("shows web links of other origins", () => {
    expect(webPage("https://docs.example.com/a?b#c", app)).toMatchObject({
      id: "https://docs.example.com/a?b#c",
      title: "docs.example.com",
      content: { type: "web", url: "https://docs.example.com/a?b#c" },
    });
  });

  it("leaves the app's own origin and other schemes to the browser", () => {
    for (const href of [
      "https://vandra.example/other",
      "/relative",
      "javascript:alert(1)",
      "mailto:a@b.c",
      "file:///etc/passwd",
    ])
      expect(webPage(href, app)).toBeUndefined();
  });
});
