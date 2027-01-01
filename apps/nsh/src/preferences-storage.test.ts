import { expect, test } from "nsh/test";
import {
  createPreferenceSaver,
  createPreferenceStore,
  isFollowUpPreference,
  type PreferencesState,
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

function defaultPrefs(): PreferenceValues {
  return {
    theme: "system",
    enterSends: true,
    pictureQuality: "auto",
    language: "system",
    followUp: "queue",
    defaultPermission: "last-used",
  };
}

test("createPreferenceStore keeps status blocked while loading, on failed load, and while saving", async () => {
  let committed = defaultPrefs();
  let status: PreferencesState = "loading";
  let lastError = "";
  let failRead = true;
  let releaseWrite!: () => void;

  const store = createPreferenceStore({
    read: async () => {
      if (failRead) throw new Error("storage unavailable");
      return JSON.stringify({ defaultPermission: "read-only" });
    },
    write: () =>
      new Promise<void>((resolve) => {
        releaseWrite = resolve;
      }),
    readCommitted: () => committed,
    commit: (values) => {
      committed = values;
    },
    onStatusChange: (next, err) => {
      status = next;
      lastError = err;
    },
  });

  // Failed initial load stays in error state and surfaces the error instead of becoming ready.
  await store.load();
  expect(status).toBe("error");
  expect(lastError).toBe("storage unavailable");
  expect(committed.defaultPermission).toBe("last-used");

  // Unrelated updates during a failed load do not clobber unknown stored defaultPermission.
  await expect(store.update({ theme: "dark" })).rejects.toThrow("storage unavailable");
  expect(status).toBe("error");

  // Retrying load after storage recovers restores persisted defaultPermission and unblocks.
  failRead = false;
  await store.load();
  expect(status).toBe("ready");
  expect(lastError).toBe("");
  expect(committed.defaultPermission).toBe("read-only");

  // Starting a save synchronously marks status as saving until the write commits.
  const saving = store.update({ defaultPermission: "ask" });
  expect(status).toBe("saving");
  expect(committed.defaultPermission).toBe("read-only");
  releaseWrite();
  await saving;
  expect(status).toBe("ready");
  expect(committed.defaultPermission).toBe("ask");
});

test("createPreferenceStore waits for initial load before writing unrelated updates and allows explicit defaultPermission recovery", async () => {
  let committed = defaultPrefs();
  let status: PreferencesState = "loading";
  let resolveRead!: (raw: string | null) => void;
  const written: string[] = [];

  const store = createPreferenceStore({
    read: () =>
      new Promise<string | null>((resolve) => {
        resolveRead = resolve;
      }),
    write: async (raw) => {
      written.push(raw);
    },
    readCommitted: () => committed,
    commit: (values) => {
      committed = values;
    },
    onStatusChange: (next) => {
      status = next;
    },
  });

  const loading = store.load();
  const themeUpdate = store.update({ theme: "dark" });
  expect(status).toBe("loading");

  resolveRead(JSON.stringify({ defaultPermission: "read-only" }));
  await Promise.all([loading, themeUpdate]);

  expect(status).toBe("ready");
  expect(committed.theme).toBe("dark");
  expect(committed.defaultPermission).toBe("read-only");
  expect(written).toHaveLength(1);
  expect(JSON.parse(written[0]!)).toMatchObject({
    theme: "dark",
    defaultPermission: "read-only",
  });

  // When storage read fails with an I/O error, never overwrite unread storage.
  let errorCommitted = defaultPrefs();
  let errorStatus: PreferencesState = "loading";
  const unreadableWrites: string[] = [];
  const brokenStore = createPreferenceStore({
    read: async () => {
      throw new Error("storage offline");
    },
    write: async (raw) => {
      unreadableWrites.push(raw);
    },
    readCommitted: () => errorCommitted,
    commit: (values) => {
      errorCommitted = values;
    },
    onStatusChange: (next) => {
      errorStatus = next;
    },
  });
  await brokenStore.load();
  expect(errorStatus).toBe("error");
  await expect(brokenStore.update({ defaultPermission: "read-only" })).rejects.toThrow(
    "storage offline",
  );
  expect(errorStatus).toBe("error");
  expect(unreadableWrites).toHaveLength(0);

  // Empty string and corrupted JSON are treated as corrupt (not absent).
  let emptyStatus: PreferencesState = "loading";
  const emptyStore = createPreferenceStore({
    read: async () => "",
    write: async () => {},
    readCommitted: defaultPrefs,
    commit: () => {},
    onStatusChange: (next) => {
      emptyStatus = next;
    },
  });
  await emptyStore.load();
  expect(emptyStatus).toBe("error");

  // Partially corrupt record recovers valid fields and lets explicit defaultPermission repair it.
  let corruptCommitted = defaultPrefs();
  let corruptStatus: PreferencesState = "loading";
  const repairedWrites: string[] = [];
  const corruptStore = createPreferenceStore({
    read: async () => JSON.stringify({ theme: "dark", defaultPermission: "bogus" }),
    write: async (raw) => {
      repairedWrites.push(raw);
    },
    readCommitted: () => corruptCommitted,
    commit: (values) => {
      corruptCommitted = values;
    },
    onStatusChange: (next) => {
      corruptStatus = next;
    },
  });
  await corruptStore.load();
  expect(corruptStatus).toBe("error");
  expect(corruptCommitted.theme).toBe("dark");
  await corruptStore.update({ defaultPermission: "read-only" });
  expect(corruptStatus).toBe("ready");
  expect(corruptCommitted.theme).toBe("dark");
  expect(corruptCommitted.defaultPermission).toBe("read-only");
  expect(JSON.parse(repairedWrites[0]!)).toMatchObject({
    theme: "dark",
    defaultPermission: "read-only",
  });
});
