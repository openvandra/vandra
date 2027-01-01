import { Storage, setColorScheme, signal } from "nsh";
import { type LanguagePreference, languagePreference } from "./language.ts";
import {
  createPreferenceStore,
  type PreferencesState,
  type PreferenceValues,
} from "./preferences-storage.ts";
import type { DefaultPermissionPreference } from "./shared/defaultPermission.ts";
import type { FollowUpPreference, PictureQuality, ThemePreference } from "./views/SettingsPage.tsx";

export const themePreference = signal<ThemePreference>("system");
export const enterSends = signal(true);
export const followUpBehavior = signal<FollowUpPreference>("queue");
export const defaultPermissionPreference = signal<DefaultPermissionPreference>("last-used");
export const pictureQuality = signal<PictureQuality>("auto");
export const preferencesStatus = signal<PreferencesState>("loading");
export const preferencesError = signal("");

const preferenceStore = createPreferenceStore({
  read: () => Storage.getItem("native-preferences"),
  write: (raw) => Storage.setItem("native-preferences", raw),
  readCommitted: () => ({
    theme: themePreference(),
    enterSends: enterSends(),
    pictureQuality: pictureQuality(),
    language: languagePreference(),
    followUp: followUpBehavior(),
    defaultPermission: defaultPermissionPreference(),
  }),
  commit: (values) => {
    pictureQuality.set(values.pictureQuality);
    languagePreference.set(values.language);
    themePreference.set(values.theme);
    enterSends.set(values.enterSends);
    followUpBehavior.set(values.followUp);
    defaultPermissionPreference.set(values.defaultPermission);
    setColorScheme(values.theme);
  },
  onStatusChange: (status, error) => {
    preferencesStatus.set(status);
    preferencesError.set(error);
  },
});

void preferenceStore.load();

export function reloadPreferences(): Promise<void> {
  return preferenceStore.load();
}

export function updatePreferences(patch: Partial<PreferenceValues>): Promise<void> {
  return preferenceStore.update(patch);
}

export function savePreferences(
  theme: ThemePreference,
  sends: boolean,
  quality?: PictureQuality,
  language?: LanguagePreference,
  followUp?: FollowUpPreference,
  defaultPermission?: DefaultPermissionPreference,
): Promise<void> {
  const patch: Partial<PreferenceValues> = { theme, enterSends: sends };
  if (quality !== undefined) patch.pictureQuality = quality;
  if (language !== undefined) patch.language = language;
  if (followUp !== undefined) patch.followUp = followUp;
  if (defaultPermission !== undefined) patch.defaultPermission = defaultPermission;
  return updatePreferences(patch);
}
