import { getMessageLocale } from "../../../web/src/shared/messages.ts";

const units: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 365 * 86400],
  ["month", 30 * 86400],
  ["week", 7 * 86400],
  ["day", 86400],
  ["hour", 3600],
  ["minute", 60],
];

// A list words a time on every row; a formatter is made once per language.
const formats = new Map<string, Intl.RelativeTimeFormat>();

// relative words how long ago ms was, in the reader's language: "3 hours
// ago". A time past now, from a page's now gone stale or another clock, is
// now.
export function relative(
  ms: number,
  now = Date.now(),
  locale: string = getMessageLocale(),
  style: Intl.RelativeTimeFormatStyle = "long",
): string {
  const key = `${locale}\n${style}`;
  let ago = formats.get(key);
  if (!ago) {
    ago = new Intl.RelativeTimeFormat(locale, { numeric: "auto", style });
    formats.set(key, ago);
  }
  const sec = Math.min(ms - now, 0) / 1000;
  const [unit, size] = units.find(([, size]) => Math.abs(sec) >= size) ?? ["minute", 60];
  return ago.format(Math.round(sec / size), unit);
}
