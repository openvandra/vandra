import { en } from "./locales/en.ts";

const loadMessages = {
  "zh-Hans": () => import("./locales/zh-Hans.ts").then(({ zhHans }) => zhHans),
  ja: () => import("./locales/ja.ts").then(({ ja }) => ja),
  ko: () => import("./locales/ko.ts").then(({ ko }) => ko),
};

export type MessageKey = keyof typeof en;
export type Language = "en" | keyof typeof loadMessages;
type Messages = Record<MessageKey, string>;

const subscribers = new Set<() => void>();
let language: Language = "en";
let messages: Messages = en;
let latestRequest = 0;
let numberFormat: Intl.NumberFormat | undefined;

export function getMessageLocale(): Language {
  return language;
}

export function subscribeMessages(listener: () => void): () => void {
  subscribers.add(listener);
  return () => {
    subscribers.delete(listener);
  };
}

export async function changeMessageLocale(next: Language): Promise<void> {
  const request = ++latestRequest;
  if (next === language) return;
  const catalog = next === "en" ? en : await loadMessages[next]();
  // A slower import must not replace a more recent selection.
  if (request !== latestRequest) return;
  language = next;
  messages = catalog;
  numberFormat = undefined;
  for (const listener of subscribers) listener();
}

export function t(key: MessageKey, params: Record<string, string | number | bigint> = {}): string {
  return messages[key].replace(/\{(\w+)\}/g, (_, name: string) => {
    if (!Object.hasOwn(params, name)) return "";
    const value = params[name];
    if (typeof value === "number" || typeof value === "bigint") {
      numberFormat ??= new Intl.NumberFormat(language);
      return numberFormat.format(value);
    }
    return value ?? "";
  });
}
