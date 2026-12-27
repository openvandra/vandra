import { languageOptions } from "../shared/language.ts";
import { getMessageLocale } from "../shared/messages.ts";

// Store language tags on the Node. Keep the native names consistent
// with the interface language picker, even in another interface locale.
export const translationLanguages: readonly { label: string; value: string }[] = [
  ...languageOptions,
  { value: "zh", label: "中文" },
  { value: "zh-Hant", label: "繁體中文" },
  { value: "es", label: "Español" },
  { value: "fr", label: "Français" },
  { value: "de", label: "Deutsch" },
  { value: "pt", label: "Português" },
  { value: "it", label: "Italiano" },
  { value: "nl", label: "Nederlands" },
  { value: "pl", label: "Polski" },
  { value: "ru", label: "Русский" },
  { value: "uk", label: "Українська" },
  { value: "tr", label: "Türkçe" },
  { value: "ar", label: "العربية" },
  { value: "he", label: "עברית" },
  { value: "hi", label: "हिन्दी" },
  { value: "th", label: "ไทย" },
  { value: "vi", label: "Tiếng Việt" },
  { value: "id", label: "Bahasa Indonesia" },
];

const tag = /^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8}){0,2}$/;

export function languageChoice(code: string) {
  return translationLanguages.find((option) => option.value === code)?.value ?? "";
}
function name(code: string, locale: string) {
  try {
    return new Intl.DisplayNames([locale], { type: "language", fallback: "none" }).of(code);
  } catch {
    return undefined;
  }
}

export function languageLabel(code: string) {
  return (
    translationLanguages.find((option) => option.value === code)?.label ?? name(code, code) ?? code
  );
}

// Other languages can be entered by name, in the current locale or
// their own. A BCP 47 tag still works for uncommon regional variants.
const other =
  "af am az be bg bn bo bs ca cs cy da el eo et eu fa fi fil ga gl gu ha hr hu hy is ka kk km kn ku la lo lt lv mk ml mn mr ms mt my ne no pa ro si sk sl sq sr sv sw ta te tl ur uz yue".split(
    " ",
  );
const aliases = new Map<string, Map<string, string>>();
function names(locale: string) {
  const cached = aliases.get(locale);
  if (cached) return cached;
  const map = new Map<string, string>();
  for (const code of [...other, ...translationLanguages.map((option) => option.value)]) {
    for (const label of [name(code, locale), name(code, "en"), languageLabel(code)]) {
      if (label) map.set(label.toLowerCase(), code);
    }
  }
  aliases.set(locale, map);
  return map;
}

export function languageCode(input: string) {
  const value = input.trim();
  if (tag.test(value)) return value;
  if (!value || value.length > 80) return undefined;
  return names(getMessageLocale()).get(value.toLowerCase());
}

// Reopen a custom selection by its native name when that name maps
// back to the exact saved tag, including any regional preference.
export function languageInput(code: string) {
  if (languageChoice(code)) return code;
  const label = languageLabel(code);
  return languageCode(label) === code ? label : code;
}
