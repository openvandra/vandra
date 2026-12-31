import { expect, test } from "nsh/test";
import { isFollowUpPreference, parseStoredPreferences } from "./preferences-storage.ts";

test("parseStoredPreferences parses send and follow-up preferences and ignores invalid fields", () => {
  expect(
    parseStoredPreferences(
      JSON.stringify({
        theme: "dark",
        enterSends: false,
        pictureQuality: "sharp",
        language: "zh-Hans",
        followUp: "steer",
      }),
    ),
  ).toEqual({
    theme: "dark",
    enterSends: false,
    pictureQuality: "sharp",
    language: "zh-Hans",
    followUp: "steer",
  });

  // Legacy payloads without followUp omit followUp so callers keep the default ("queue").
  expect(parseStoredPreferences(JSON.stringify({ theme: "light", enterSends: true }))).toEqual({
    theme: "light",
    enterSends: true,
  });

  // Invalid values and malformed JSON are ignored rather than throwing.
  expect(
    parseStoredPreferences(
      JSON.stringify({ theme: "neon", enterSends: "yes", followUp: "invalid" }),
    ),
  ).toEqual({});
  expect(parseStoredPreferences("{not-json")).toEqual({});
  expect(parseStoredPreferences("null")).toEqual({});
});

test("isFollowUpPreference only accepts queue and steer", () => {
  expect(isFollowUpPreference("queue")).toBe(true);
  expect(isFollowUpPreference("steer")).toBe(true);
  expect(isFollowUpPreference("send")).toBe(false);
  expect(isFollowUpPreference(undefined)).toBe(false);
});
