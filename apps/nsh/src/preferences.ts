import { Storage, setColorScheme, signal } from "nsh";
import { type LanguagePreference, languagePreference } from "./language.ts";
import { parseStoredPreferences } from "./preferences-storage.ts";
import type { FollowUpPreference, PictureQuality, ThemePreference } from "./views/SettingsPage.tsx";

export const themePreference = signal<ThemePreference>("system");
export const enterSends = signal(true);
export const followUpBehavior = signal<FollowUpPreference>("queue");
export const pictureQuality = signal<PictureQuality>("auto");
let changed = false;
void Storage.getItem("native-preferences").then((raw) => {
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
});
export async function savePreferences(
  theme: ThemePreference,
  sends: boolean,
  quality: PictureQuality = pictureQuality(),
  language: LanguagePreference = languagePreference(),
  followUp: FollowUpPreference = followUpBehavior(),
): Promise<void> {
  changed = true;
  await Storage.setItem(
    "native-preferences",
    JSON.stringify({
      theme,
      enterSends: sends,
      pictureQuality: quality,
      language,
      followUp,
    }),
  );
  pictureQuality.set(quality);
  languagePreference.set(language);
  themePreference.set(theme);
  enterSends.set(sends);
  followUpBehavior.set(followUp);
  setColorScheme(theme);
}
