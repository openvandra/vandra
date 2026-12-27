import { expect, test } from "nsh/test";
import { isLanguage, languagePreference, resolveLanguage } from "./language.ts";
import { sharedText, t } from "./views/messages.ts";

test("language selection resolves supported system locales and shared translations", () => {
  expect(resolveLanguage("system", "zh-CN")).toBe("zh-Hans");
  expect(resolveLanguage("system", "zh-Hant-TW")).toBe("en");
  expect(resolveLanguage("system", "ja-JP")).toBe("ja");
  expect(resolveLanguage("ko", "en-US")).toBe("ko");
  expect(isLanguage("unknown")).toBe(false);
  const previous = languagePreference();
  try {
    languagePreference.set("ja");
    expect(sharedText("language.title")).not.toBe("Language");
    expect(t("scheme.title")).not.toBe("Theme");
    languagePreference.set("en");
    expect(t("scheme.title")).toBe("Theme");
  } finally {
    languagePreference.set(previous);
  }
});
