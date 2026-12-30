import { expect, test } from "nsh/test";
import { isLanguage, languageOptions, languagePreference, resolveLanguage } from "./language.ts";
import { t as format } from "./shared/messages.ts";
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

test("draft errors are translated and preserve literal branch and directory names", () => {
  const previous = languagePreference();
  const branch = "synthetic-$&";
  const path = "/synthetic/{branch} ";
  const directories = new Set<string>();
  const incomplete = new Set<string>();
  try {
    for (const { value } of languageOptions) {
      languagePreference.set(value);
      directories.add(sharedText("draft.directoryChanged"));
      const warning = format("draft.incompleteCheckouts", { branch });
      expect(warning).toContain(branch);
      incomplete.add(warning);
      const checkout = format("draft.unconfirmedCheckout", { branch, path });
      expect(checkout).toContain(branch);
      expect(checkout).toContain(path);
    }
    expect(directories.size).toBe(languageOptions.length);
    expect(incomplete.size).toBe(languageOptions.length);
  } finally {
    languagePreference.set(previous);
  }
});
