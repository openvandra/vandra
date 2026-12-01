import { waitForInitialLanguage } from "./initialLanguage.ts";
import {
  changeMessageLocale,
  getMessageLocale,
  type Language,
  subscribeMessages,
} from "./messages.ts";

export const languageOptions = [
  { value: "en", label: "English" },
  { value: "zh-Hans", label: "简体中文" },
  { value: "ja", label: "日本語" },
  { value: "ko", label: "한국어" },
] as const satisfies readonly { value: Language; label: string }[];
export type LanguagePreference = Language | "system";
const storageKey = "vandra.language";

export function isLanguagePreference(value: unknown): value is LanguagePreference {
  return value === "system" || languageOptions.some((option) => option.value === value);
}

export function resolveLanguage(
  preference: LanguagePreference,
  languages: readonly string[],
): Language {
  if (preference !== "system") return preference;
  for (const tag of languages) {
    try {
      const locale = new Intl.Locale(tag);
      switch (locale.language) {
        case "en":
        case "ja":
        case "ko":
          return locale.language;
        case "zh":
          if (locale.maximize().script === "Hans") return "zh-Hans";
          break;
      }
    } catch {
      // An invalid platform language tag should not hide the next valid preference.
    }
  }
  return "en";
}

const subscribers = new Set<() => void>();
let preference: LanguagePreference = "system";

async function applyLanguage() {
  const selected = resolveLanguage(preference, navigator.languages);
  try {
    await changeMessageLocale(selected);
  } catch (error) {
    console.error(`Could not load interface language ${selected}`, error);
  }
}

function updateDocumentLanguage() {
  document.documentElement.lang = getMessageLocale();
}

export async function initializeLanguage() {
  try {
    const saved = localStorage.getItem(storageKey);
    if (isLanguagePreference(saved)) preference = saved;
  } catch {
    // Some WebViews do not expose storage on their setup origin.
  }
  updateDocumentLanguage();
  subscribeMessages(updateDocumentLanguage);
  await waitForInitialLanguage(applyLanguage());
  addEventListener("languagechange", () => {
    if (preference === "system") void applyLanguage();
  });
}

export const languagePreference = {
  get: () => preference,
  subscribe(listener: () => void) {
    subscribers.add(listener);
    return () => {
      subscribers.delete(listener);
    };
  },
  set(value: LanguagePreference) {
    preference = value;
    try {
      localStorage.setItem(storageKey, value);
    } catch {
      // Keep the preference for this page when storage is unavailable.
    }
    void applyLanguage();
    for (const listener of subscribers) listener();
  },
};
