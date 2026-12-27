import { signal } from "nsh";

export const languageOptions = [
  { value: "en", label: "English" },
  { value: "zh-Hans", label: "简体中文" },
  { value: "ja", label: "日本語" },
  { value: "ko", label: "한국어" },
] as const;
export type Language = (typeof languageOptions)[number]["value"];
export type LanguagePreference = Language | "system";
export const languagePreference = signal<LanguagePreference>("system");
export function isLanguage(value: unknown): value is LanguagePreference {
  return value === "system" || languageOptions.some((entry) => entry.value === value);
}
export function resolveLanguage(preference: LanguagePreference, locale: string): Language {
  if (preference !== "system") return preference;
  const tag = locale.toLowerCase();
  if (/^zh(?:-|$)/.test(tag) && !/(?:hant|tw|hk|mo)/.test(tag)) return "zh-Hans";
  if (/^ja(?:-|$)/.test(tag)) return "ja";
  if (/^ko(?:-|$)/.test(tag)) return "ko";
  return "en";
}
const systemLocale = new Intl.DateTimeFormat().resolvedOptions().locale;

export function currentLanguage(): Language {
  return resolveLanguage(languagePreference(), systemLocale);
}
