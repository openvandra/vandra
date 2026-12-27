export function pairExpiryTime(ms: number, now: number, locale?: string): string {
  const at = new Date(ms);
  const current = new Date(now);
  if (at.toDateString() === current.toDateString())
    return at.toLocaleTimeString(locale, { timeStyle: "short" });
  return at.toLocaleString(locale, {
    month: "short",
    day: "numeric",
    ...(at.getFullYear() === current.getFullYear() ? {} : { year: "numeric" }),
    hour: "numeric",
    minute: "2-digit",
  });
}
