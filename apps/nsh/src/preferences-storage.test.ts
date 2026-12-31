import { expect, test } from "nsh/test";
import {
  createPreferenceSaver,
  isFollowUpPreference,
  type PreferenceValues,
  parseStoredPreferences,
} from "./preferences-storage.ts";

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

test("createPreferenceSaver serializes overlapping saves without losing earlier updates", async () => {
  let committed: PreferenceValues = {
    theme: "system",
    enterSends: true,
    pictureQuality: "auto",
    language: "system",
    followUp: "queue",
  };
  const written: PreferenceValues[] = [];
  const gates: Array<() => void> = [];
  const save = createPreferenceSaver(
    () => committed,
    (values) =>
      new Promise<void>((resolve) => {
        written.push(values);
        gates.push(resolve);
      }),
    (values) => {
      committed = values;
    },
  );

  const first = save({ followUp: "steer" });
  const second = save({ enterSends: false });

  // Second write waits until first finishes, and preserves followUp: "steer".
  expect(written).toHaveLength(1);
  expect(written[0]?.followUp).toBe("steer");
  expect(written[0]?.enterSends).toBe(true);

  gates[0]!();
  await first;
  expect(written).toHaveLength(2);
  expect(written[1]?.followUp).toBe("steer");
  expect(written[1]?.enterSends).toBe(false);

  gates[1]!();
  await second;
  expect(committed.followUp).toBe("steer");
  expect(committed.enterSends).toBe(false);
});

test("createPreferenceSaver resets intended state after a failed write", async () => {
  let committed: PreferenceValues = {
    theme: "system",
    enterSends: true,
    pictureQuality: "auto",
    language: "system",
    followUp: "queue",
  };
  let failNext = true;
  const save = createPreferenceSaver(
    () => committed,
    async () => {
      if (failNext) {
        failNext = false;
        throw new Error("disk full");
      }
    },
    (values) => {
      committed = values;
    },
  );

  await expect(save({ followUp: "steer" })).rejects.toThrow("disk full");
  expect(committed.followUp).toBe("queue");

  await save({ enterSends: false });
  expect(committed.enterSends).toBe(false);
  expect(committed.followUp).toBe("queue");
});
