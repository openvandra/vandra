import { isLanguage, type LanguagePreference } from "./language.ts";
import {
  type DefaultPermissionPreference,
  isDefaultPermissionPreference,
} from "./shared/defaultPermission.ts";
import type { FollowUpPreference, PictureQuality, ThemePreference } from "./views/SettingsPage.tsx";

export type PreferenceValues = {
  theme: ThemePreference;
  enterSends: boolean;
  pictureQuality: PictureQuality;
  language: LanguagePreference;
  followUp: FollowUpPreference;
  defaultPermission: DefaultPermissionPreference;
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
  let active = false;
  let pendingPatch: Partial<PreferenceValues> | undefined;
  let pendingPromise: Promise<void> | undefined;
  let resolvePending: (() => void) | undefined;
  let rejectPending: ((cause: unknown) => void) | undefined;

  const flush = async () => {
    active = true;
    try {
      while (pendingPatch) {
        const patch = pendingPatch;
        const resolve = resolvePending!;
        const reject = rejectPending!;
        pendingPatch = undefined;
        pendingPromise = undefined;
        resolvePending = undefined;
        rejectPending = undefined;
        const next: PreferenceValues = { ...readCommitted(), ...patch };
        try {
          await write(next);
          commit(next);
          resolve();
        } catch (cause) {
          reject(cause);
        }
      }
    } finally {
      active = false;
    }
  };

  return (patch: Partial<PreferenceValues>): Promise<void> => {
    pendingPatch = { ...pendingPatch, ...patch };
    if (!pendingPromise) {
      pendingPromise = new Promise<void>((resolve, reject) => {
        resolvePending = resolve;
        rejectPending = reject;
      });
    }
    const result = pendingPromise;
    if (!active) void flush();
    return result;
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
    if (isDefaultPermissionPreference(record.defaultPermission)) {
      parsed.defaultPermission = record.defaultPermission;
    }
    return parsed;
  } catch {
    return {};
  }
}
