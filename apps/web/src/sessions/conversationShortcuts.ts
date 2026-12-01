// The native shells send the same intent as the workspace's shortcut.
export function conversationShortcuts(target: Window, mac: boolean, start: () => void) {
  let composing = false;
  const compositionStart = () => {
    composing = true;
  };
  const compositionEnd = () => {
    composing = false;
  };
  const native = () => {
    if (!composing) start();
  };
  const keydown = (event: KeyboardEvent) => {
    if (
      event.defaultPrevented ||
      event.isComposing ||
      composing ||
      event.repeat ||
      event.shiftKey ||
      event.altKey ||
      event.key.toLowerCase() !== "n"
    )
      return;
    if (mac ? !event.metaKey || event.ctrlKey : !event.ctrlKey || event.metaKey) return;
    event.preventDefault();
    start();
  };
  target.addEventListener("keydown", keydown);
  target.addEventListener("vandra:new-conversation", native);
  target.addEventListener("compositionstart", compositionStart);
  target.addEventListener("compositionend", compositionEnd);
  return () => {
    target.removeEventListener("keydown", keydown);
    target.removeEventListener("vandra:new-conversation", native);
    target.removeEventListener("compositionstart", compositionStart);
    target.removeEventListener("compositionend", compositionEnd);
  };
}
