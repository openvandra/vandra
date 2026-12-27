import { Storage, setColorScheme, signal } from "nsh";
import { isLanguage, type LanguagePreference, languagePreference } from "./language.ts";
import type { PictureQuality, ThemePreference } from "./views/SettingsPage.tsx";

export const themePreference = signal<ThemePreference>("system");
export const enterSends = signal(true);
export const pictureQuality = signal<PictureQuality>("auto");
let changed = false;
void Storage.getItem("native-preferences").then((raw) => {
  if (!raw || changed) return;
  try {
    const value = JSON.parse(raw);
    if (["system", "light", "dark"].includes(value.theme)) {
      themePreference.set(value.theme);
      setColorScheme(value.theme);
    }
    if (isLanguage(value.language)) languagePreference.set(value.language);
    if (["auto", "save-data", "sharp"].includes(value.pictureQuality))
      pictureQuality.set(value.pictureQuality);
    if (typeof value.enterSends === "boolean") enterSends.set(value.enterSends);
  } catch {
    /* Ignore an unreadable local preference; identities are stored separately. */
  }
});
export async function savePreferences(
  theme: ThemePreference,
  sends: boolean,
  quality: PictureQuality = pictureQuality(),
  language: LanguagePreference = languagePreference(),
): Promise<void> {
  changed = true;
  await Storage.setItem(
    "native-preferences",
    JSON.stringify({ theme, enterSends: sends, pictureQuality: quality, language }),
  );
  pictureQuality.set(quality);
  languagePreference.set(language);
  themePreference.set(theme);
  enterSends.set(sends);
  setColorScheme(theme);
}
