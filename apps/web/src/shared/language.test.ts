import { describe, expect, it } from "vitest";
import { resolveLanguage } from "./language.ts";
import { en } from "./locales/en.ts";
import { ja } from "./locales/ja.ts";
import { ko } from "./locales/ko.ts";
import { zhHans } from "./locales/zh-Hans.ts";
import {
  changeMessageLocale,
  getMessageLocale,
  type MessageKey,
  subscribeMessages,
  t,
} from "./messages.ts";

describe("interface language", () => {
  it("honors an explicit preference and matches supported browser variants in order", () => {
    expect(resolveLanguage("ko", ["en-US"])).toBe("ko");
    expect(resolveLanguage("system", ["zh-TW", "ja-JP"])).toBe("ja");
    expect(resolveLanguage("system", ["zh-CN", "ko-KR"])).toBe("zh-Hans");
    expect(resolveLanguage("system", ["invalid_tag", "de-DE"])).toBe("en");
  });

  it("changes locale only once the catalog is ready and inserts literal values", async () => {
    const seen: string[] = [];
    const unsubscribe = subscribeMessages(() => seen.push(t("language.title")));
    try {
      const pending = changeMessageLocale("ja");
      expect(t("language.title")).toBe(en["language.title"]);
      await pending;
      expect(t("microphone.numbered", { n: "2" })).toBe("マイク 2");
      expect(t("microphone.numbered", { n: 1234 })).toBe(
        `マイク ${new Intl.NumberFormat("ja").format(1234)}`,
      );
      expect(t("command.rejected", { message: "<stopped>" })).toContain("<stopped>");
      await changeMessageLocale("en");
      expect(t("command.rejected", { message: "<stopped>" })).toBe("Not done: <stopped>");
      expect(seen).toEqual([ja["language.title"], en["language.title"]]);
    } finally {
      unsubscribe();
      await changeMessageLocale("en");
    }
  });

  it("keeps the latest selection when another catalog is still loading", async () => {
    const pending = changeMessageLocale("ko");
    await changeMessageLocale("en");
    await pending;
    expect(getMessageLocale()).toBe("en");
    expect(t("language.title")).toBe(en["language.title"]);
  });

  it("keeps the translated key set and interpolation variables consistent", () => {
    const variables = (value: string) =>
      [...value.matchAll(/\{(\w+)\}/g)].map(([, key]) => key).sort();
    const keys = Object.keys(en).sort();
    const messageKeys = new Set(keys);
    const untranslated: string[] = [];
    for (const [locale, catalog] of Object.entries({ en, "zh-Hans": zhHans, ja, ko })) {
      expect(Object.keys(catalog).sort(), locale).toEqual(keys);
      for (const [key, value] of Object.entries(catalog)) {
        expect(value.trim(), `${locale}: ${key}`).not.toBe("");
        if (messageKeys.has(value.trim())) untranslated.push(`${locale}: ${key} → ${value}`);
        expect(variables(value)).toEqual(variables(en[key as MessageKey]));
      }
    }
    expect(untranslated).toEqual([]);
  });
});
