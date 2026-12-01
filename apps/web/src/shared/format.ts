import { getMessageLocale } from "./messages.ts";

// A formatter can live at module scope while following the selected language.
function localizedFormat<Value>(create: (locale: string) => (value: Value) => string) {
  let cached: { locale: string; format: (value: Value) => string } | undefined;
  return (value: Value): string => {
    const locale = getMessageLocale();
    if (cached?.locale !== locale) cached = { locale, format: create(locale) };
    return cached.format(value);
  };
}

export function numberFormat(options?: Intl.NumberFormatOptions) {
  return localizedFormat<number | bigint>(
    (locale) => new Intl.NumberFormat(locale, options).format,
  );
}

export function dateTimeFormat(options?: Intl.DateTimeFormatOptions) {
  return localizedFormat<number | Date>(
    (locale) => new Intl.DateTimeFormat(locale, options).format,
  );
}

export const formatNumber = numberFormat();
export const formatPercent = numberFormat({ style: "percent", maximumFractionDigits: 0 });
