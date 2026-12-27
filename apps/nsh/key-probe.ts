import { keymap, Storage } from "nsh";
import type { NativeClient } from "./src/client/client.ts";

const actions: Record<string, () => void> = {};

/** `keymap.bind`, which also keeps what each shortcut does for `answerKeys`. */
export function bindKeys(bindings: Record<string, () => void>, options: { when: "always" }) {
  Object.assign(actions, bindings);
  return keymap.bind(bindings, options);
}

/**
 * Does what mod+shift+N does once the agent has said "Key N.". A test's own
 * key presses do not arrive on Android, so there it asks by message.
 */
export function answerKeys(client: NativeClient) {
  const answered = new Set<string>();
  return client.watch((state) => {
    const last = state.items.findLast((item) => item.kind.case === "agent");
    const text = last?.kind.case === "agent" ? last.kind.value.text : "";
    const key = /^Key (\S)\.$/.exec(text)?.[1];
    const idle = state.sessions.find((s) => s.id === state.selected)?.state === 1;
    if (!key || !idle || answered.has(key)) return;
    answered.add(key);
    // Not from inside the client's own update.
    setTimeout(() => {
      actions[`mod+shift+${key}`]?.();
      void Storage.setItem("key-answered", key);
    }, 0);
  });
}
