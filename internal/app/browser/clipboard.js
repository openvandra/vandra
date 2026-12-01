(() => {
  if (window.top !== window || window.__vandraClipboard) return;
  const limit = 1 << 20;
  let text = "";
  const set = (value) => {
    if (new TextEncoder().encode(value).length > limit)
      throw new DOMException("Clipboard text exceeds 1 MiB", "QuotaExceededError");
    text = value;
    document.dispatchEvent(
      new CustomEvent("vandraClipboard", {
        detail: JSON.stringify({ t: "clipboard", text }),
      }),
    );
  };
  const selected = () => {
    const el = document.activeElement;
    return el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement
      ? el.value.slice(el.selectionStart ?? 0, el.selectionEnd ?? 0)
      : String(getSelection() || "");
  };
  for (const type of ["copy", "cut"]) {
    document.addEventListener(
      type,
      (event) => {
        const fallback = selected();
        let copied = "";
        // Registered during capture, after the page's existing window
        // listeners. Native clipboard data becomes unreadable after dispatch.
        const snapshot = (current) => {
          if (current === event) copied = event.clipboardData?.getData("text/plain") ?? "";
        };
        window.addEventListener(type, snapshot);
        // A microtask can run between native event listeners. Publish only
        // after the whole dispatch, including the page's cancellation.
        setTimeout(() => {
          window.removeEventListener(type, snapshot);
          try {
            set(event.defaultPrevented ? copied : fallback);
          } catch {}
        });
      },
      true,
    );
  }
  const api = navigator.clipboard;
  if (api) {
    api.writeText = async (value) => set(String(value));
    api.readText = async () => text;
    api.write = async (items) => {
      const item = items.find((item) => item.types.includes("text/plain"));
      if (!item) throw new DOMException("Only plain text is supported", "NotSupportedError");
      set(await (await item.getType("text/plain")).text());
    };
    api.read = async () => [
      new ClipboardItem({ "text/plain": new Blob([text], { type: "text/plain" }) }),
    ];
  }
  window.__vandraClipboard = {
    copy: async () => {
      const fallback = selected();
      const data = new DataTransfer();
      const event = new ClipboardEvent("copy", {
        bubbles: true,
        cancelable: true,
        clipboardData: data,
      });
      const native = (document.activeElement || document.body).dispatchEvent(event);
      set(native ? fallback : data.getData("text/plain"));
      await Promise.resolve();
      return text;
    },
    paste: (value) => {
      let target = document.activeElement;
      while (target?.shadowRoot?.activeElement) target = target.shadowRoot.activeElement;
      // The parent must never receive text intended for an embedded origin.
      // Chromium's native insertion routes to the focused frame instead.
      if (target instanceof HTMLIFrameElement || target instanceof HTMLFrameElement) return false;
      // A paste from a viewer is not a new copy to broadcast back.
      text = value;
      const data = new DataTransfer();
      data.setData("text/plain", value);
      const event = new ClipboardEvent("paste", {
        bubbles: true,
        cancelable: true,
        clipboardData: data,
      });
      if ((target || document.body).dispatchEvent(event))
        document.execCommand("insertText", false, value);
      return true;
    },
  };
})();
