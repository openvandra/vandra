import { create } from "@bufbuild/protobuf";
import { GuestSchema, QueuedMessageSchema, TranslationCopySchema } from "@vandra/app";
import { expect, test } from "vitest";
import { ownsGuest } from "./guestModel.ts";
import {
  canSendOriginal,
  originalWebLink,
  outgoingCopy,
  passiveMarkdown,
  replyCopy,
  steerOccurrences,
  translatedBody,
} from "./translation.ts";
import {
  languageChoice,
  languageCode,
  languageInput,
  languageLabel,
} from "./translationLanguages.ts";

test("binds a draft to the right turn even when two translations are identical", () => {
  const copies = ["早安", "早上好"].map((text, i) =>
    create(TranslationCopySchema, { outgoing: true, text, source: "Morning", turn: String(i) }),
  );
  expect(outgoingCopy(copies, "Morning", "0")?.text).toBe("早安");
  expect(outgoingCopy(copies, "Morning", "2")).toBeUndefined();
  expect(outgoingCopy(copies, "Morning", undefined)).toBeUndefined();
});
test("a rewritten reply cannot display an obsolete translation", () => {
  const copies = [create(TranslationCopySchema, { item: "m", text: "早上好", source: "Morning" })];
  expect(replyCopy(copies, "m", "Morning again")?.text).toBe("早上好");
  expect(replyCopy(copies, "m", "Evening")).toBeUndefined();
  expect(replyCopy(copies, "other", "Morning")).toBeUndefined();
});

test("resolves common languages by name and keeps a custom preference", () => {
  expect(languageChoice("zh-Hans")).toBe("zh-Hans");
  expect(languageChoice("zh")).toBe("zh");
  expect(languageChoice("pt-AO")).toBe("");
  expect(languageCode(" Português ")).toBe("pt");
  expect(languageCode("日本語")).toBe("ja");
  expect(languageCode("Gaeilge")).toBe("ga");
  expect(languageCode(" pt-AO ")).toBe("pt-AO");
  expect(languageCode("unsafe\ncode")).toBeUndefined();
  expect(languageInput("ga")).toBe("Gaeilge");
  expect(languageInput("pt-AO")).toBe("pt-AO");
  expect(languageLabel("en")).toBe("English");
  expect(languageLabel("zh-Hans")).toContain("中文");
});
test("composes completed Markdown and the live tail without rewriting either", () => {
  const source = "# Review\n\n";
  const text = "# 概览\n\n";
  const tail = "| Name |\n| --- |\n| Draft";
  const copy = create(TranslationCopySchema, { item: "answer", source, text });
  expect(translatedBody(copy, source + tail)).toBe(text + tail);
  expect(translatedBody(copy, "Changed")).toBe("Changed");
});
test("allows explicit original web destinations only", () => {
  const source = "[guide](https://example.org/guide)";
  expect(originalWebLink("https://example.org/guide", source)).toBe(true);
  expect(originalWebLink("https://example.org/guide", "See https://example.org/guide.")).toBe(true);
  expect(originalWebLink("https://example.org", "See https://example.org.invalid")).toBe(false);
  for (const href of [
    "https://example.org/new",
    "https://example.org/gui",
    "file:///tmp/a",
    "https://example.org@other.test/",
    "https://example.org/guide\nextra",
    "vandra://session",
    "javascript:void(0)",
    "data:text/plain,hello",
    "//example.org/guide",
  ]) {
    expect(originalWebLink(href, `${source} ${href.replace(/^https:.*/, "")}`)).toBe(false);
  }
});

test("makes raw elements and image references inert without touching code", () => {
  const children = [
    { type: "html", value: '<source src="https://example.org/">' },
    { type: "image", url: "https://example.org/i", alt: "caption" },
    { type: "imageReference", alt: "reference" },
    { type: "code", value: "<video>" },
  ];
  passiveMarkdown({ type: "root", children: [{ type: "paragraph", children }] });
  expect(children).toEqual([
    { type: "text", value: '<source src="https://example.org/">' },
    { type: "text", value: "caption" },
    { type: "text", value: "reference" },
    { type: "code", value: "<video>" },
  ]);
});

test("matches repeated steering by turn and occurrence without guessing after eviction", () => {
  const copies = ["继续", "接着", "然后"].map((text, i) =>
    create(TranslationCopySchema, {
      outgoing: true,
      steer: true,
      text,
      source: "Continue",
      turn: i === 0 ? "a" : "b",
    }),
  );
  expect(outgoingCopy(copies, "Continue", "a", { index: 0, total: 1 })?.text).toBe("继续");
  const occurrences = steerOccurrences(
    ["Continue", "Pause", "Continue"].map((text, i) => ({
      kind: "message",
      role: "user",
      steer: true,
      text,
      id: String(i),
      live: false,
    })),
  );
  expect(outgoingCopy(copies, "Continue", "b", occurrences.get("0"))?.text).toBe("接着");
  expect(outgoingCopy(copies, "Continue", "b", occurrences.get("2"))?.text).toBe("然后");
  expect(outgoingCopy(copies.slice(2), "Continue", "b", { index: 0, total: 2 })).toBeUndefined();
  expect(outgoingCopy(copies, "Continue", "a")).toBeUndefined();
});

test("a pending steer cannot stand in for a confirmed prompt", () => {
  const pending = create(TranslationCopySchema, {
    outgoing: true,
    source: "Wait",
    text: "等",
    turn: "a",
    delivering: true,
    steer: true,
  });
  expect(outgoingCopy([pending], "Wait", "a")).toBeUndefined();
  expect(outgoingCopy([pending], "Wait", "a", { index: 0, total: 1 })).toBeUndefined();
});

test("offers an original choice to the author and owner devices only", () => {
  const entry = create(QueuedMessageSchema, { translation: { held: true } });
  const share = Uint8Array.of(1);
  const device = Uint8Array.of(2);
  const own = (guest: typeof entry.guest) => ownsGuest(guest, share, undefined, device);
  expect(canSendOriginal(entry, own)).toBe(false);
  entry.guest = create(GuestSchema, { share, device, anonymous: true });
  expect(canSendOriginal(entry, own)).toBe(true);
  entry.guest.device = Uint8Array.of(3);
  expect(canSendOriginal(entry, own)).toBe(false);
  expect(canSendOriginal(entry)).toBe(true);
});
