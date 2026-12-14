// The native shells send the same intent as the workspace's shortcut.
export function conversationShortcuts(
  target: Window,
  mac: boolean,
  commands: {
    state: () => { modal: boolean; draft: boolean };
    start: () => void;
    focus: () => void;
  },
) {
  let composing = false;
  const compositionStart = () => {
    composing = true;
  };
  const compositionEnd = () => {
    composing = false;
  };
  const native = () => {
    const state = commands.state();
    if (composing || state.modal) return;
    if (state.draft) commands.focus();
    else commands.start();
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
    native();
  };
  target.addEventListener("keydown", keydown, { capture: true });
  target.addEventListener("vandra:new-conversation", native);
  target.addEventListener("compositionstart", compositionStart);
  target.addEventListener("compositionend", compositionEnd);
  return () => {
    target.removeEventListener("keydown", keydown, { capture: true });
    target.removeEventListener("vandra:new-conversation", native);
    target.removeEventListener("compositionstart", compositionStart);
    target.removeEventListener("compositionend", compositionEnd);
  };
}
