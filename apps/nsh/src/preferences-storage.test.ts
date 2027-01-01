import { expect, test } from "nsh/test";
import {
  createPreferenceSaver,
  isFollowUpPreference,
  type PreferenceValues,
  parseStoredPreferences,
} from "./preferences-storage.ts";

test("parseStoredPreferences parses send, follow-up, and default permission preferences and ignores invalid fields", () => {
  expect(
    parseStoredPreferences(
      JSON.stringify({
        theme: "dark",
        enterSends: false,
        pictureQuality: "sharp",
        language: "zh-Hans",
        followUp: "steer",
        defaultPermission: "dangerous",
      }),
    ),
  ).toEqual({
    theme: "dark",
    enterSends: false,
    pictureQuality: "sharp",
    language: "zh-Hans",
    followUp: "steer",
    defaultPermission: "dangerous",
  });

  // Legacy payloads without followUp or defaultPermission omit them so callers keep defaults.
  expect(parseStoredPreferences(JSON.stringify({ theme: "light", enterSends: true }))).toEqual({
    theme: "light",
    enterSends: true,
  });

  // Invalid values and malformed JSON are ignored rather than throwing.
  expect(
    parseStoredPreferences(
      JSON.stringify({
        theme: "neon",
        enterSends: "yes",
        followUp: "invalid",
        defaultPermission: "acceptEdits",
      }),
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

test("createPreferenceSaver coalesces overlapping saves without losing earlier updates", async () => {
  let committed: PreferenceValues = {
    theme: "system",
    enterSends: true,
    pictureQuality: "auto",
    language: "system",
    followUp: "queue",
    defaultPermission: "last-used",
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
  const third = save({ theme: "dark" });

  // Pending saves coalesce into a single bounded next write while the first is in flight.
  expect(second).toBe(third);
  expect(written).toHaveLength(1);
  expect(written[0]?.followUp).toBe("steer");
  expect(written[0]?.enterSends).toBe(true);

  gates[0]!();
  await first;
  expect(written).toHaveLength(2);
  expect(written[1]?.followUp).toBe("steer");
  expect(written[1]?.enterSends).toBe(false);
  expect(written[1]?.theme).toBe("dark");

  gates[1]!();
  await Promise.all([second, third]);
  expect(committed.followUp).toBe("steer");
  expect(committed.enterSends).toBe(false);
  expect(committed.theme).toBe("dark");
});

test("createPreferenceSaver does not apply a failed save to a queued follow-up save", async () => {
  let committed: PreferenceValues = {
    theme: "system",
    enterSends: true,
    pictureQuality: "auto",
    language: "system",
    followUp: "queue",
    defaultPermission: "last-used",
  };
  const written: PreferenceValues[] = [];
  let rejectFirst!: (cause: Error) => void;
  let call = 0;
  const save = createPreferenceSaver(
    () => committed,
    (values) => {
      written.push(values);
      if (call++ === 0) {
        return new Promise<void>((_, reject) => {
          rejectFirst = reject;
        });
      }
      return Promise.resolve();
    },
    (values) => {
      committed = values;
    },
  );

  const first = save({ followUp: "steer" });
  const second = save({ enterSends: false });

  rejectFirst(new Error("disk full"));
  await expect(first).rejects.toThrow("disk full");
  await second;

  // The second write is built from the last committed state, so failed steer is not applied.
  expect(written).toHaveLength(2);
  expect(written[1]?.enterSends).toBe(false);
  expect(written[1]?.followUp).toBe("queue");
  expect(committed.enterSends).toBe(false);
  expect(committed.followUp).toBe("queue");
});
