import { currentLanguage } from "../language.ts";
import { formatNumber } from "./format.ts";
import { en } from "./locales/en.ts";
import { ja } from "./locales/ja.ts";
import { ko } from "./locales/ko.ts";
import { zhHans } from "./locales/zh-Hans.ts";

const catalogs = { en, "zh-Hans": zhHans, ja, ko };
export type MessageKey = keyof typeof en;
export { currentLanguage as getMessageLocale };

export function sharedText(key: MessageKey): string {
  return catalogs[currentLanguage()][key];
}

export function t(key: MessageKey, params: Record<string, string | number | bigint> = {}): string {
  return sharedText(key).replace(/\{(\w+)\}/g, (_, name: string) => {
    if (!Object.hasOwn(params, name)) return "";
    const value = params[name];
    if (typeof value === "number" || typeof value === "bigint") return formatNumber(value);
    return value ?? "";
  });
}
