import { getMessageLocale } from "../shared/messages.ts";

// moment words a time of day as the reader's locale does, with its day
// unless it is today.
export function moment(ms: number): string {
  const today = new Date(ms).toDateString() === new Date().toDateString();
  return new Intl.DateTimeFormat(getMessageLocale(), {
    ...(today ? {} : { weekday: "short", month: "short", day: "numeric" }),
    hour: "numeric",
    minute: "2-digit",
  }).format(ms);
}
