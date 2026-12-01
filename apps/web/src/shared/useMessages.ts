import { useSyncExternalStore } from "react";
import { getMessageLocale, subscribeMessages, t } from "./messages.ts";

export function useMessages() {
  useSyncExternalStore(subscribeMessages, getMessageLocale, getMessageLocale);
  return t;
}
