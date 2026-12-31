import { isLanguage, type LanguagePreference } from "./language.ts";
import type { FollowUpPreference, PictureQuality, ThemePreference } from "./views/SettingsPage.tsx";

export type PreferenceValues = {
  theme: ThemePreference;
  enterSends: boolean;
  pictureQuality: PictureQuality;
  language: LanguagePreference;
  followUp: FollowUpPreference;
};

export type StoredPreferences = Partial<PreferenceValues>;

export function isFollowUpPreference(value: unknown): value is FollowUpPreference {
  return value === "queue" || value === "steer";
}

export function createPreferenceSaver(
  readCommitted: () => PreferenceValues,
  write: (values: PreferenceValues) => Promise<void>,
  commit: (values: PreferenceValues) => void,
) {
  let intended: PreferenceValues | undefined;
  let queue: Promise<void> = Promise.resolve();
  let version = 0;

  return (patch: Partial<PreferenceValues>): Promise<void> => {
    const next: PreferenceValues = { ...(intended ?? readCommitted()), ...patch };
    intended = next;
    const token = ++version;
    const run = queue.then(async () => {
      await write(next);
      commit(next);
      if (version === token) intended = undefined;
    });
    queue = run.catch(() => {
      if (version === token) intended = undefined;
    });
    return run;
  };
}

export function parseStoredPreferences(raw: string): StoredPreferences {
  try {
    const value: unknown = JSON.parse(raw);
    if (!value || typeof value !== "object") return {};
    const record = value as Record<string, unknown>;
    const parsed: StoredPreferences = {};
    if (record.theme === "system" || record.theme === "light" || record.theme === "dark") {
      parsed.theme = record.theme;
    }
    if (isLanguage(record.language)) parsed.language = record.language;
    if (
      record.pictureQuality === "auto" ||
      record.pictureQuality === "save-data" ||
      record.pictureQuality === "sharp"
    ) {
      parsed.pictureQuality = record.pictureQuality;
    }
    if (typeof record.enterSends === "boolean") parsed.enterSends = record.enterSends;
    if (isFollowUpPreference(record.followUp)) parsed.followUp = record.followUp;
    return parsed;
  } catch {
    return {};
  }
}
