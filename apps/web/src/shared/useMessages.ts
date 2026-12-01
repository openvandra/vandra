import { useSyncExternalStore } from "react";
import { getMessageLocale, subscribeMessages, t } from "./messages.ts";

export function useMessageLocale() {
  return useSyncExternalStore(subscribeMessages, getMessageLocale, getMessageLocale);
}

export function useMessages() {
  useMessageLocale();
  return t;
}
