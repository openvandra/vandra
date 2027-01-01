import { Storage, setColorScheme, signal } from "nsh";
import { type LanguagePreference, languagePreference } from "./language.ts";
import {
  createPreferenceSaver,
  type PreferenceValues,
  parseStoredPreferences,
} from "./preferences-storage.ts";
import type { DefaultPermissionPreference } from "./shared/defaultPermission.ts";
import type { FollowUpPreference, PictureQuality, ThemePreference } from "./views/SettingsPage.tsx";

export const themePreference = signal<ThemePreference>("system");
export const enterSends = signal(true);
export const followUpBehavior = signal<FollowUpPreference>("queue");
export const defaultPermissionPreference = signal<DefaultPermissionPreference>("last-used");
export const pictureQuality = signal<PictureQuality>("auto");
export const preferencesLoaded = signal(false);
let changed = false;
void Storage.getItem("native-preferences")
  .then((raw) => {
    if (!raw || changed) return;
    const value = parseStoredPreferences(raw);
    if (value.theme) {
      themePreference.set(value.theme);
      setColorScheme(value.theme);
    }
    if (value.language) languagePreference.set(value.language);
    if (value.pictureQuality) pictureQuality.set(value.pictureQuality);
    if (value.enterSends !== undefined) enterSends.set(value.enterSends);
    if (value.followUp) followUpBehavior.set(value.followUp);
    if (value.defaultPermission) defaultPermissionPreference.set(value.defaultPermission);
  })
  .catch(() => {})
  .finally(() => {
    preferencesLoaded.set(true);
  });

const persistPreferences = createPreferenceSaver(
  () => ({
    theme: themePreference(),
    enterSends: enterSends(),
    pictureQuality: pictureQuality(),
    language: languagePreference(),
    followUp: followUpBehavior(),
    defaultPermission: defaultPermissionPreference(),
  }),
  (values) => Storage.setItem("native-preferences", JSON.stringify(values)),
  (values) => {
    pictureQuality.set(values.pictureQuality);
    languagePreference.set(values.language);
    themePreference.set(values.theme);
    enterSends.set(values.enterSends);
    followUpBehavior.set(values.followUp);
    defaultPermissionPreference.set(values.defaultPermission);
    setColorScheme(values.theme);
  },
);

export function updatePreferences(patch: Partial<PreferenceValues>): Promise<void> {
  changed = true;
  preferencesLoaded.set(true);
  return persistPreferences(patch);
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
