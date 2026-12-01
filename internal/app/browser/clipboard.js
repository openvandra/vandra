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
  const events = new WeakMap();
  const writes = new WeakMap();
  const getData = DataTransfer.prototype.getData;
  // Native clipboard data expires after dispatch. Record successful writes
  // while it is accessible, even when a handler stops propagation.
  const track = (prototype, methods) => {
    for (const method of methods) {
      const native = prototype[method];
      prototype[method] = function (...args) {
        const result = Reflect.apply(native, this, args);
        const pending = writes.get(this);
        if (pending && pending.event.eventPhase !== 0) {
          pending.copied = Reflect.apply(getData, pending.data, ["text/plain"]);
          pending.written = true;
        }
        return result;
      };
    }
  };
  track(DataTransfer.prototype, ["setData", "clearData"]);
  track(DataTransferItemList.prototype, ["add", "remove", "clear"]);
  const capture = (event) => {
    const existing = events.get(event);
    if (existing) return existing;
    let complete;
    const pending = {
      event,
      data: event.clipboardData,
      items: event.clipboardData?.items,
      fallback: selected(),
      copied: "",
      written: false,
      error: undefined,
      done: new Promise((resolve) => {
        complete = resolve;
      }),
    };
    events.set(event, pending);
    if (pending.data) {
      writes.set(pending.data, pending);
      writes.set(pending.items, pending);
    }
    // A microtask can run between native event listeners. One task owns the
    // final outcome for both native events and our synthetic copy request.
    setTimeout(() => {
      if (pending.data) {
        writes.delete(pending.data);
        writes.delete(pending.items);
      }
      try {
        if (!event.defaultPrevented) set(pending.fallback);
        else if (pending.written) set(pending.copied);
        // Cancellation without a recorded write leaves the clipboard alone.
      } catch (error) {
        pending.error = error;
      }
      complete();
    });
    return pending;
  };
  for (const type of ["copy", "cut"]) window.addEventListener(type, capture, true);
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
      const data = new DataTransfer();
      const event = new ClipboardEvent("copy", {
        bubbles: true,
        cancelable: true,
        clipboardData: data,
      });
      const pending = capture(event);
      (document.activeElement || document.body).dispatchEvent(event);
      await pending.done;
      if (pending.error) throw pending.error;
      return text;
    },
    paste: (value) => {
      let target = document.activeElement;
      while (target?.shadowRoot?.activeElement) target = target.shadowRoot.activeElement;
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
    },
  };
})();
